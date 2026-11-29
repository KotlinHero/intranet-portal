package auth

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func newTestController(t *testing.T, password string) (*Controller, *time.Time) {
	t.Helper()
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	c := New(Config{
		Password:   password,
		Secret:     "test-secret",
		PortalHost: "intranet.example.com",
		BaseDomain: "example.com",
		TTL:        7 * 24 * time.Hour,
		Secure:     true,
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	c.now = func() time.Time { return now }
	return c, &now
}

func postLogin(c *Controller, password, next, ip string) *httptest.ResponseRecorder {
	form := url.Values{"password": {password}, "next": {next}}
	req := httptest.NewRequest(http.MethodPost, "http://intranet.example.com/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = ip
	rr := httptest.NewRecorder()
	c.ServeLogin(rr, req)
	return rr
}

func sessionCookie(rr *httptest.ResponseRecorder) *http.Cookie {
	for _, ck := range rr.Result().Cookies() {
		if ck.Name == CookieName {
			return ck
		}
	}
	return nil
}

func authenticatedRequest(c *Controller, ck *http.Cookie) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "http://intranet.example.com/", nil)
	req.AddCookie(ck)
	return req
}

func TestLoginAndSession(t *testing.T) {
	c, _ := newTestController(t, "correct horse")

	req := httptest.NewRequest(http.MethodGet, "http://intranet.example.com/login", nil)
	rr := httptest.NewRecorder()
	c.ServeLogin(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "访问密码") {
		t.Fatalf("登录页异常: code=%d body=%.120s", rr.Code, rr.Body.String())
	}
	head := httptest.NewRecorder()
	c.ServeLogin(head, httptest.NewRequest(http.MethodHead, "http://intranet.example.com/login", nil))
	if head.Code != http.StatusOK || head.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("HEAD /login 异常: code=%d headers=%v", head.Code, head.Header())
	}

	bad := postLogin(c, "wrong", "/", "192.0.2.10:1234")
	if bad.Code != http.StatusUnauthorized {
		t.Fatalf("错误密码应 401，得到 %d", bad.Code)
	}
	if sessionCookie(bad) != nil {
		t.Fatal("错误密码不应下发 Cookie")
	}

	ok := postLogin(c, "correct horse", "/sites?x=1", "192.0.2.10:1234")
	if ok.Code != http.StatusFound {
		t.Fatalf("正确密码应 302，得到 %d: %.200s", ok.Code, ok.Body.String())
	}
	if got := ok.Header().Get("Location"); got != "/sites?x=1" {
		t.Fatalf("跳转地址不对: %q", got)
	}
	ck := sessionCookie(ok)
	if ck == nil {
		t.Fatal("登录成功没有下发 Cookie")
	}
	if strings.TrimPrefix(ck.Domain, ".") != "example.com" || !ck.HttpOnly || !ck.Secure {
		t.Fatalf("Cookie 属性不对: %+v", ck)
	}
	if ck.SameSite != http.SameSiteLaxMode {
		t.Fatalf("SameSite 应为 Lax: %v", ck.SameSite)
	}
	if !c.Authenticated(authenticatedRequest(c, ck)) {
		t.Fatal("会话 Cookie 应通过校验")
	}

	// 篡改签名
	bad2 := *ck
	bad2.Value = ck.Value[:len(ck.Value)-1] + "x"
	if c.Authenticated(authenticatedRequest(c, &bad2)) {
		t.Fatal("被篡改的 Cookie 不应通过")
	}
}

func TestSessionExpiry(t *testing.T) {
	c, now := newTestController(t, "pw")
	rr := postLogin(c, "pw", "/", "192.0.2.1:1")
	ck := sessionCookie(rr)
	if ck == nil {
		t.Fatal("no cookie")
	}
	*now = now.Add(8 * 24 * time.Hour)
	if c.Authenticated(authenticatedRequest(c, ck)) {
		t.Fatal("过期会话不应通过")
	}
}

func TestRateLimit(t *testing.T) {
	c, now := newTestController(t, "pw")
	for i := 0; i < maxFails; i++ {
		if rr := postLogin(c, "bad", "/", "192.0.2.2:1"); rr.Code != http.StatusUnauthorized {
			t.Fatalf("第 %d 次失败应 401，得到 %d", i+1, rr.Code)
		}
	}
	blocked := postLogin(c, "pw", "/", "192.0.2.2:1")
	if blocked.Code != http.StatusTooManyRequests {
		t.Fatalf("触发限速后应 429，得到 %d", blocked.Code)
	}
	if blocked.Header().Get("Retry-After") == "" {
		t.Fatal("429 应带 Retry-After")
	}
	// 另一个 IP 不受影响
	if rr := postLogin(c, "pw", "/", "192.0.2.3:1"); rr.Code != http.StatusFound {
		t.Fatalf("其他 IP 应正常登录，得到 %d", rr.Code)
	}
	*now = now.Add(blockFor + time.Minute)
	if rr := postLogin(c, "pw", "/", "192.0.2.2:1"); rr.Code != http.StatusFound {
		t.Fatalf("封禁到期后应可登录，得到 %d", rr.Code)
	}
}

func TestSafeNext(t *testing.T) {
	c, _ := newTestController(t, "pw")
	cases := map[string]string{
		"":                                   "/",
		"/demo/x":                            "/demo/x",
		"//evil.com/x":                       "/",
		"https://intranet.example.com/a?b=1": "https://intranet.example.com/a?b=1",
		"https://demo.example.com/x":         "https://demo.example.com/x",
		"http://demo.example.com/x":          "https://demo.example.com/x",
		"https://evil.com/x":                 "/",
		"javascript:alert(1)":                "/",
		"https://example.com.evil.com/x":     "/",
	}
	for in, want := range cases {
		if got := c.safeNext(in); got != want {
			t.Errorf("safeNext(%q)=%q，期望 %q", in, got, want)
		}
	}
}

func TestDisabled(t *testing.T) {
	c, _ := newTestController(t, "")
	if c.Enabled() {
		t.Fatal("空密码不应启用登录")
	}
	rr := postLogin(c, "", "/", "192.0.2.4:1")
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("未配置密码时登录应 503，得到 %d", rr.Code)
	}
	req := httptest.NewRequest(http.MethodGet, "http://intranet.example.com/", nil)
	if c.Authenticated(req) {
		t.Fatal("未启用时不应判定为已登录")
	}
}

func TestLocalCookieDomain(t *testing.T) {
	c := New(Config{Password: "pw", PortalHost: "127.0.0.1:9000", BaseDomain: "localhost"}, nil)
	if c.CookieDomain() != "" {
		t.Fatalf("localhost 不应设置 Domain，得到 %q", c.CookieDomain())
	}
}
