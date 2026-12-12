package proxy

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/KotlinHero/intranet-portal/internal/config"
	"github.com/KotlinHero/intranet-portal/internal/sites"
)

// 入口路径解析后还是根路径时，门户不能再跳转 —— 否则就是 302 到自己，
// 浏览器报 ERR_TOO_MANY_REDIRECTS（线上 jkgl 就是这么挂的）。
func TestEntryURL(t *testing.T) {
	const base = "https://demo.example.com"
	cases := []struct{ name, entry, want string }{
		{"空路径", "", ""},
		{"空白", "   ", ""},
		{"根路径", "/", ""},
		{"根路径带查询", "/?x=1", ""},
		{"根路径带锚点", "/#/login", ""},
		{"普通入口", "/demo/index.html", base + "/demo/index.html"},
		{"目录入口", "/oa/", base + "/oa/"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := entryURL(base, c.entry); got != c.want {
				t.Fatalf("entryURL(%q) = %q, want %q", c.entry, got, c.want)
			}
		})
	}
}

// 站点入口填 "/" 时，根路径必须直接反代到上游，而不是 302 回自己。
func TestRootEntryPathIsProxied(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "fake-upstream:"+r.URL.RequestURI())
	}))
	defer up.Close()
	u, err := url.Parse(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}

	h := handlerWithSites(t, []sites.Site{{
		Slug: "jkgl", Name: "健康管理平台", Target: "192.168.2.77:80",
		EntryPath: "/", LocalPort: port, Enabled: true,
	}})

	cases := []struct{ name, target string }{
		{"根路径", "https://jkgl.example.com/"},
		{"根路径带查询", "https://jkgl.example.com/?from=nav"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rr := do(h, http.MethodGet, c.target, nil)
			if rr.Code == http.StatusFound {
				t.Fatalf("不能再跳转（Location=%q），否则就是自跳死循环", rr.Header().Get("Location"))
			}
			if rr.Code != http.StatusOK {
				t.Fatalf("应直接反代上游，得到 %d %.120s", rr.Code, rr.Body.String())
			}
			if !strings.HasPrefix(rr.Body.String(), "fake-upstream:/") {
				t.Fatalf("响应不是来自上游: %.120s", rr.Body.String())
			}
		})
	}
}

// 正常的非根入口仍然要跳，别把功能一起修没了。
func TestNonRootEntryPathRedirects(t *testing.T) {
	h := handlerWithSites(t, []sites.Site{{
		Slug: "demo", Name: "Demo", Target: "192.168.2.10:8080",
		EntryPath: "/demo/index.html", LocalPort: 29999, Enabled: true,
	}})
	rr := do(h, http.MethodGet, "https://demo.example.com/", nil)
	if rr.Code != http.StatusFound {
		t.Fatalf("入口路径非根时应 302，得到 %d", rr.Code)
	}
	if want := "https://demo.example.com/demo/index.html"; rr.Header().Get("Location") != want {
		t.Fatalf("跳转地址 %q，期望 %q", rr.Header().Get("Location"), want)
	}
}

func handlerWithSites(t *testing.T, list []sites.Site) *Handler {
	t.Helper()
	cfg := &config.Config{
		PortalHost:   "intranet.example.com",
		BaseDomain:   "example.com",
		PublicScheme: "https",
	}
	store, err := sites.Open(filepath.Join(t.TempDir(), "sites.json"), 1, 65535)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(list); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(cfg, store, log, nil)
}
