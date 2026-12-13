package proxy

import (
	"bytes"
	"net/http"
	"testing"
	"time"
)

func TestImmutableURL(t *testing.T) {
	cases := []struct {
		path, query string
		want        bool
	}{
		{"/static/js/manage.09b73bed908771576424.js", "", true},
		{"/static/js/0.8cdd07a8c8b4bb8b2d9d.js", "", true},
		{"/Assets/app.1a2b3c4d.css", "", true},
		{"/static/js/extend.min.js", "v=1751009999037", true},
		{"/static/js/extend.min.js", "VER=abcdef123456", true},
		{"/static/img/logo.png", "hash=3f2a1b0c9d8e", true},
		{"/static/js/extend.min.js", "v=1", false},
		{"/static/js/app.js", "", false},
		{"/api/Home/GetCalendarPlan", "", false},
		{"/static/js/app.js", "id=1234567", false},
		{"/static/js/app.js", "", false},
	}
	for _, c := range cases {
		if got := immutableURL(c.path, c.query); got != c.want {
			t.Fatalf("immutableURL(%q, %q) = %v，期望 %v", c.path, c.query, got, c.want)
		}
	}
}

// 内容哈希资源用长 TTL，普通资源仍用默认 TTL；命中缓存后也必须保持。
func TestImmutableURLCacheMaxAge(t *testing.T) {
	body := bytes.Repeat([]byte("var a=1;\n"), 300)
	h, hits := newCachingHandlerOpts(t, time.Minute, nil,
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write(body)
		})

	// 第一次回源：内容哈希 URL 应该是长 TTL（24h，见测试 helper）。
	rr := siteGet(h, "/static/js/manage.09b73bed908771576424.js", nil)
	if cc := rr.Header().Get("Cache-Control"); cc != "private, max-age=86400" {
		t.Fatalf("哈希资源应下发长 TTL，得到 %q", cc)
	}
	// 第二次命中门户缓存：TTL 不能退回默认值。
	rr = siteGet(h, "/static/js/manage.09b73bed908771576424.js", nil)
	if cc := rr.Header().Get("Cache-Control"); cc != "private, max-age=86400" {
		t.Fatalf("缓存命中后应保持长 TTL，得到 %q", cc)
	}
	if got := *hits; got != 1 {
		t.Fatalf("第二次应命中缓存，上游实际被请求 %d 次", got)
	}

	// 普通资源：仍是默认 TTL。
	rr = siteGet(h, "/static/js/app.js", nil)
	if cc := rr.Header().Get("Cache-Control"); cc != "private, max-age=60" {
		t.Fatalf("普通资源应下发默认 TTL，得到 %q", cc)
	}
}
