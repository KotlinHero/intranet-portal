package proxy

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KotlinHero/intranet-portal/internal/auth"
	"github.com/KotlinHero/intranet-portal/internal/config"
	"github.com/KotlinHero/intranet-portal/internal/sites"
)

func testHandler(t *testing.T, password string) *Handler {
	t.Helper()
	cfg := &config.Config{
		PortalHost:   "intranet.example.com",
		BaseDomain:   "example.com",
		PublicScheme: "https",
	}
	store, err := sites.Open(filepath.Join(t.TempDir(), "sites.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save([]sites.Site{
		{Slug: "demo", Name: "Demo", Target: "192.168.1.10:8080", LocalPort: 29999, Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(cfg, store, log, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("portal"))
	}))
	h.SetSession(auth.New(auth.Config{
		Password:   password,
		Secret:     "test-secret",
		PortalHost: cfg.PortalHost,
		BaseDomain: cfg.BaseDomain,
		TTL:        24 * time.Hour,
		Secure:     true,
	}, log))
	return h
}

func do(h http.Handler, method, target string, form url.Values) *httptest.ResponseRecorder {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, target, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestAuthGatePortal(t *testing.T) {
	h := testHandler(t, "pw")

	if rr := do(h, http.MethodGet, "https://intranet.example.com/", nil); rr.Code != http.StatusFound {
		t.Fatalf("未登录访问首页应 302，得到 %d", rr.Code)
	} else if want := "https://intranet.example.com/login?next=%2F"; rr.Header().Get("Location") != want {
		t.Fatalf("跳转地址 %q，期望 %q", rr.Header().Get("Location"), want)
	}

	if rr := do(h, http.MethodGet, "https://intranet.example.com/api/sites", nil); rr.Code != http.StatusUnauthorized {
		t.Fatalf("未登录访问 API 应 401，得到 %d", rr.Code)
	}

	if rr := do(h, http.MethodGet, "https://intranet.example.com/healthz", nil); rr.Code != http.StatusOK {
		t.Fatalf("/healthz 应豁免，得到 %d", rr.Code)
	}
	if rr := do(h, http.MethodGet, "https://intranet.example.com/api/agent/desired", nil); rr.Code != http.StatusOK {
		t.Fatalf("agent API 应豁免，得到 %d", rr.Code)
	}
	if rr := do(h, http.MethodGet, "https://intranet.example.com/api/admin/sites", nil); rr.Code != http.StatusOK {
		t.Fatalf("admin API 应豁免（由 X-Admin-Token 把关），得到 %d", rr.Code)
	}

	login := do(h, http.MethodGet, "https://intranet.example.com/login", nil)
	if login.Code != http.StatusOK || !strings.Contains(login.Body.String(), "访问密码") {
		t.Fatalf("登录页异常: %d %.100s", login.Code, login.Body.String())
	}

	bad := do(h, http.MethodPost, "https://intranet.example.com/login", url.Values{"password": {"nope"}})
	if bad.Code != http.StatusUnauthorized {
		t.Fatalf("错误密码应 401，得到 %d", bad.Code)
	}

	ok := do(h, http.MethodPost, "https://intranet.example.com/login", url.Values{"password": {"pw"}, "next": {"/"}})
	if ok.Code != http.StatusFound {
		t.Fatalf("正确密码应 302，得到 %d", ok.Code)
	}
	var ck *http.Cookie
	for _, c := range ok.Result().Cookies() {
		if c.Name == auth.CookieName {
			ck = c
		}
	}
	if ck == nil {
		t.Fatal("登录成功没有 Cookie")
	}

	req := httptest.NewRequest(http.MethodGet, "https://intranet.example.com/", nil)
	req.AddCookie(ck)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || rr.Body.String() != "portal" {
		t.Fatalf("带会话访问应 200，得到 %d %.80s", rr.Code, rr.Body.String())
	}

	out := httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "https://intranet.example.com/logout", nil)
	h.ServeHTTP(out, req)
	if out.Code != http.StatusFound || out.Header().Get("Location") != "/login" {
		t.Fatalf("登出应回 /login，得到 %d %q", out.Code, out.Header().Get("Location"))
	}
	if ck2 := out.Result().Cookies(); len(ck2) == 0 || ck2[0].MaxAge >= 0 {
		t.Fatalf("登出应清 Cookie: %+v", ck2)
	}
}

func TestAuthGateSite(t *testing.T) {
	h := testHandler(t, "pw")
	rr := do(h, http.MethodGet, "https://demo.example.com/demo/index.html", nil)
	if rr.Code != http.StatusFound {
		t.Fatalf("未登录访问站点应 302，得到 %d", rr.Code)
	}
	want := "https://intranet.example.com/login?next=" + url.QueryEscape("https://demo.example.com/demo/index.html")
	if got := rr.Header().Get("Location"); got != want {
		t.Fatalf("站点跳转 %q，期望 %q", got, want)
	}
}

func TestAuthGateUnknownHost(t *testing.T) {
	h := testHandler(t, "pw")
	if rr := do(h, http.MethodGet, "https://evil.example.net/", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("域外 Host 应 404（不是登录跳转），得到 %d", rr.Code)
	}
	if rr := do(h, http.MethodGet, "https://a.b.example.com/", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("深层子域应 404，得到 %d", rr.Code)
	}
}

func TestAuthGateDisabled(t *testing.T) {
	h := testHandler(t, "")
	if rr := do(h, http.MethodGet, "https://intranet.example.com/", nil); rr.Code != http.StatusOK {
		t.Fatalf("未配置密码时不拦，得到 %d", rr.Code)
	}
}

// /agent 是"部署 agent"页面与下载入口。它走的是登录会话，不是豁免路径 ——
// 这条测试就是锁死这个决定：谁把 /agent 加进 authExempt，这里会立刻红。
func TestAgentDownloadRequiresLogin(t *testing.T) {
	h := testHandler(t, "pw")

	for _, path := range []string{"/agent", "/agent/download?arch=386"} {
		rr := do(h, http.MethodGet, "https://intranet.example.com"+path, nil)
		if rr.Code != http.StatusFound {
			t.Fatalf("未登录访问 %s 应 302 到登录页，得到 %d", path, rr.Code)
		}
		want := "https://intranet.example.com/login?next=" + url.QueryEscape(path)
		if got := rr.Header().Get("Location"); got != want {
			t.Fatalf("%s 跳转 %q，期望 %q", path, got, want)
		}
	}

	// 站点子域上不该有下载入口（只有门户域名才有）。
	if rr := do(h, http.MethodGet, "https://demo.example.com/agent", nil); rr.Code != http.StatusFound {
		t.Fatalf("子域 /agent 仍应走登录跳转，得到 %d", rr.Code)
	}
}

// 直连入口（Caddy 在 8443）时，Host 会带端口。登录跳转和站点入口跳转都必须
// 保留端口，否则浏览器会被送回 443 —— 那时可能根本没有服务。
func TestAuthGateKeepsNonDefaultPort(t *testing.T) {
	h := testHandler(t, "pw")

	rr := do(h, http.MethodGet, "https://demo.example.com:8443/lsehr/index.html", nil)
	if rr.Code != http.StatusFound {
		t.Fatalf("未登录应 302，得到 %d", rr.Code)
	}
	want := "https://intranet.example.com:8443/login?next=" +
		url.QueryEscape("https://demo.example.com:8443/lsehr/index.html")
	if got := rr.Header().Get("Location"); got != want {
		t.Fatalf("跳转 %q，期望 %q", got, want)
	}

	// 站点根路径 → 入口页的跳转同样要带端口
	rr = do(h, http.MethodGet, "https://demo.example.com:8443/", nil)
	if rr.Code != http.StatusFound {
		t.Fatalf("根路径应 302，得到 %d", rr.Code)
	}
	if got, want := rr.Header().Get("Location"), "https://intranet.example.com:8443/login?next="+url.QueryEscape("https://demo.example.com:8443/"); got != want {
		t.Fatalf("根路径跳转 %q，期望 %q", got, want)
	}
}
