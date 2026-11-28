package proxy

import (
	"net/http"
	"testing"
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
			rewriteLocation(h, upstream, public, "https")
			if got := h.Get("Location"); got != c.want {
				t.Fatalf("rewriteLocation(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestNormalizeHost(t *testing.T) {
	cases := map[string]string{
		"DEMO.KotlinHero.Tech":      "demo.example.com",
		"demo.example.com:443":  "demo.example.com",
		"  intranet.example.com": "intranet.example.com",
	}
	for in, want := range cases {
		if got := normalizeHost(in); got != want {
			t.Fatalf("normalizeHost(%q) = %q, want %q", in, got, want)
		}
	}
}
