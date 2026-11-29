package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAuthConfig(t *testing.T) {
	t.Setenv("PORTAL_PASSWORD", "pw")
	t.Setenv("AUTH_SESSION_TTL", "2h")
	c, err := Load(nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	if c.AuthPassword != "pw" {
		t.Fatalf("AuthPassword=%q", c.AuthPassword)
	}
	if c.AuthSessionTTL != 2*time.Hour {
		t.Fatalf("TTL=%v", c.AuthSessionTTL)
	}

	t.Setenv("AUTH_SESSION_TTL", "nope")
	if _, err := Load(nil, "test"); err == nil {
		t.Fatal("非法 AUTH_SESSION_TTL 应报错")
	}
}

func TestUplinkHostKeysFromEnvAndFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	t.Setenv("UPLINK_HOST_KEYS", "ssh-ed25519 AAAA-env1 a\nssh-ed25519 AAAA-env2 b")
	t.Setenv("UPLINK_HOST_KEYS_FILE", "")
	if err := os.WriteFile(filepath.Join(dir, "uplink_host_keys"), []byte("ssh-ed25519 AAAA-file c\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.UplinkHostKeys) != 3 {
		t.Fatalf("UplinkHostKeys = %v", cfg.UplinkHostKeys)
	}
	if cfg.UplinkHostKeys[2] != "ssh-ed25519 AAAA-file c" {
		t.Fatalf("文件来源的 key 不在最后: %v", cfg.UplinkHostKeys)
	}
}

// 直连入口跑在 8443 时，所有对外 URL 都必须带端口 —— 否则登录跳转、站点入口
// 链接会把浏览器送回 443（那里可能根本没有服务）。
func TestPublicURLIncludesNonDefaultPort(t *testing.T) {
	cases := []struct {
		name    string
		scheme  string
		port    int
		reqHost string
		want    string
	}{
		{"https 默认端口不带", "https", 0, "demo.example.com", "https://demo.example.com"},
		{"https 显式 443 不带", "https", 443, "demo.example.com", "https://demo.example.com"},
		{"https 8443 带端口", "https", 8443, "demo.example.com", "https://demo.example.com:8443"},
		{"http 默认端口不带", "http", 0, "demo.example.com", "http://demo.example.com"},
		{"http 8080 带端口", "http", 8080, "demo.example.com", "http://demo.example.com:8080"},
		// 请求自己带端口时以请求为准：同一个进程同时服务 CF(443) 与直连(8443)
		{"请求带 8443 优先", "https", 0, "demo.example.com:8443", "https://demo.example.com:8443"},
		{"请求带默认端口则不重复", "https", 0, "demo.example.com:443", "https://demo.example.com"},
		{"请求带端口覆盖 PUBLIC_PORT", "https", 9443, "demo.example.com:8443", "https://demo.example.com:8443"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := &Config{PublicScheme: c.scheme, PublicPort: c.port}
			if got := cfg.PublicURL(c.reqHost, "demo.example.com"); got != c.want {
				t.Fatalf("PublicURL = %q，期望 %q", got, c.want)
			}
		})
	}
}

func TestPublicPortFromEnv(t *testing.T) {
	t.Setenv("PUBLIC_PORT", "8443")
	cfg, err := Load([]string{}, "test")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PublicPort != 8443 {
		t.Fatalf("PublicPort = %d", cfg.PublicPort)
	}
	if got := cfg.PublicURL(cfg.PortalHost, cfg.PortalHost); !strings.HasSuffix(got, ":8443") {
		t.Fatalf("PublicURL = %q，应带 :8443", got)
	}
}
