package config

import (
	"os"
	"path/filepath"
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
