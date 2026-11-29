package config

import (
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
