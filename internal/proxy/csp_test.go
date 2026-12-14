package proxy

import (
	"net/http"
	"testing"

	"github.com/KotlinHero/intranet-portal/internal/config"
	"github.com/KotlinHero/intranet-portal/internal/sites"
)

// applySiteCSP 只该在 HTML 200 上加头，其余情况一律不动。
func TestApplySiteCSP(t *testing.T) {
	const policy = "script-src 'self' 'unsafe-inline'"
	cases := []struct {
		name        string
		policy      string
		status      int
		contentType string
		want        string
	}{
		{"HTML 下发", policy, http.StatusOK, "text/html; charset=utf-8", policy},
		{"HTML 无 charset", policy, http.StatusOK, "text/html", policy},
		{"非 HTML 不下发", policy, http.StatusOK, "application/javascript", ""},
		{"空策略不下发", "", http.StatusOK, "text/html", ""},
		{"错误状态不下发", policy, http.StatusNotFound, "text/html", ""},
		{"304 不下发", policy, http.StatusNotModified, "text/html", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := &http.Response{StatusCode: c.status, Header: http.Header{}}
			res.Header.Set("Content-Type", c.contentType)
			applySiteCSP(res, c.policy)
			if got := res.Header.Get("Content-Security-Policy"); got != c.want {
				t.Fatalf("CSP = %q，期望 %q", got, c.want)
			}
		})
	}
}

// 上游自己下发的 CSP 不能被覆盖：多条 CSP 浏览器取交集，追加才是安全的。
func TestApplySiteCSPKeepsUpstreamPolicy(t *testing.T) {
	res := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}}
	res.Header.Set("Content-Type", "text/html")
	res.Header.Set("Content-Security-Policy", "frame-ancestors 'none'")
	applySiteCSP(res, "img-src 'self'")
	if got := res.Header.Values("Content-Security-Policy"); len(got) != 2 {
		t.Fatalf("期望两条 CSP，实际 %v", got)
	}
}

// 端到端：站点配了 CSP，HTML 响应要带上，且响应体不许被改。
func TestSiteCSPAppliedToHTML(t *testing.T) {
	const policy = "script-src 'self' 'unsafe-inline'; img-src 'self' data: blob:"
	page := []byte("<!doctype html><html><body>hi</body></html>")
	h, _ := newCachingHandlerOpts(t, 0, func(_ *config.Config, s *sites.Site) { s.CSP = policy },
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(page)
		})

	rr := siteGet(h, "/Home/Home", nil)
	if got := rr.Header().Get("Content-Security-Policy"); got != policy {
		t.Fatalf("HTML 响应应带站点 CSP，得到 %q", got)
	}
	if rr.Body.String() != string(page) {
		t.Fatalf("注入 CSP 不该改动响应体，得到 %q", rr.Body.String())
	}
}

// 站点没配 CSP 时不能凭空加一个，否则会把老系统打坏。
func TestSiteCSPDisabledByDefault(t *testing.T) {
	h, _ := newCachingHandler(t, 0, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html></html>"))
	})
	if got := siteGet(h, "/Home/Home", nil).Header().Get("Content-Security-Policy"); got != "" {
		t.Fatalf("默认不该下发 CSP，得到 %q", got)
	}
}
