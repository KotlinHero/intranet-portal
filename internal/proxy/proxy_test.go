package proxy

import (
	"net/http"
	"testing"
	"time"
)

func TestRewriteLocation(t *testing.T) {
	const (
		upstream = "127.0.0.1:20011"
		public   = "demo.example.com"
	)

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"上游地址整体替换", "http://127.0.0.1:20011/demo/index.html", "https://demo.example.com/demo/index.html"},
		{"localhost 也替换", "http://localhost:20011/a?b=1", "https://demo.example.com/a?b=1"},
		{"已是公开域名只升级协议", "http://demo.example.com/x", "https://demo.example.com/x"},
		{"https 保持不变", "https://demo.example.com/x", "https://demo.example.com/x"},
		{"相对跳转原样保留", "/demo/index.html", "/demo/index.html"},
		{"外部站点不动", "https://example.com/x", "https://example.com/x"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := http.Header{}
			h.Set("Location", c.in)
			rewriteLocation(h, upstream, public, public, "https")
			if got := h.Get("Location"); got != c.want {
				t.Fatalf("rewriteLocation(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// 直连非 443 端口时，Location 改写必须带上端口，否则浏览器会跑回 443。
func TestRewriteLocationWithPublicPort(t *testing.T) {
	const (
		upstream   = "127.0.0.1:20011"
		publicHost = "demo.example.com"
		authority  = "demo.example.com:8443"
	)
	cases := []struct{ name, in, want string }{
		{"上游地址→对外域名+端口", "http://127.0.0.1:20011/demo/index.html", "https://demo.example.com:8443/demo/index.html"},
		{"应用自己写的域名补端口", "http://demo.example.com/x", "https://demo.example.com:8443/x"},
		{"已经是带端口的地址", "https://demo.example.com:8443/x", "https://demo.example.com:8443/x"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := http.Header{}
			h.Set("Location", c.in)
			rewriteLocation(h, upstream, publicHost, authority, "https")
			if got := h.Get("Location"); got != c.want {
				t.Fatalf("rewriteLocation(%q) = %q，期望 %q", c.in, got, c.want)
			}
		})
	}
}

func TestNormalizeHost(t *testing.T) {
	cases := map[string]string{
		"DEMO.Example.COM":       "demo.example.com",
		"demo.example.com:443":   "demo.example.com",
		"  intranet.example.com": "intranet.example.com",
	}
	for in, want := range cases {
		if got := normalizeHost(in); got != want {
			t.Fatalf("normalizeHost(%q) = %q, want %q", in, got, want)
		}
	}
}

// 站点机的隧道是 SSH 之上的：新建一次上游连接要 0.4–4.8 秒，复用热连接只要 50ms。
// Go 的默认 MaxIdleConnsPerHost 是 2，浏览器并发 6 条时会有 4 条每次请求都重连 ——
// 这条测试就是防止有人把 Transport 改回默认值。
func TestUpstreamTransportKeepsConnectionsWarm(t *testing.T) {
	h := testHandler(t, "")
	site, ok := h.store.BySlug("demo")
	if !ok {
		t.Fatal("测试装置里应该有 demo 站点")
	}
	rp := h.proxyFor(site)

	tr, ok := rp.Transport.(*http.Transport)
	if !ok || tr == nil {
		t.Fatalf("反代必须使用自定义 Transport（否则走 http.DefaultTransport，每 host 只留 2 条空闲连接）")
	}
	if tr.MaxIdleConnsPerHost < 16 {
		t.Fatalf("MaxIdleConnsPerHost = %d，太小：隧道连接很贵，必须保持在几十条", tr.MaxIdleConnsPerHost)
	}
	if tr.IdleConnTimeout < 60*time.Second {
		t.Fatalf("IdleConnTimeout = %v，太短：会把热连接丢掉", tr.IdleConnTimeout)
	}
	if !tr.DisableCompression {
		t.Error("DisableCompression 应为 true：压缩交给上游/Cloudflare，代理端不重复处理")
	}
}
