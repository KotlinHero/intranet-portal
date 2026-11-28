package agents

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRegisterConflictOnClonedImages(t *testing.T) {
	r, err := Open(filepath.Join(t.TempDir(), "agents.json"))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := r.Register(Agent{ID: "3f9c21ab", Label: "pc1", PublicKey: "ssh-ed25519 AAA1"}, "fp-1"); err != nil {
		t.Fatalf("首次登记应成功: %v", err)
	}

	// 同一台机器换版本重装：指纹相同 → 允许
	if _, err := r.Register(Agent{ID: "3f9c21ab", Label: "pc1", Version: "0.2.0"}, "fp-1"); err != nil {
		t.Fatalf("同机重装应成功: %v", err)
	}

	// 克隆镜像：同 ID 不同指纹 → 拒绝
	if _, err := r.Register(Agent{ID: "3f9c21ab", Label: "pc2"}, "fp-2"); err != ErrConflict {
		t.Fatalf("克隆镜像应返回 ErrConflict，得到 %v", err)
	}
}

func TestRegisterKeepsFirstSeenAndKey(t *testing.T) {
	dir := t.TempDir()
	r, err := Open(filepath.Join(dir, "agents.json"))
	if err != nil {
		t.Fatal(err)
	}

	first, err := r.Register(Agent{ID: "abcd1234", Label: "pc", PublicKey: "ssh-ed25519 KEY"}, "fp")
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.Register(Agent{ID: "abcd1234", Label: "pc-renamed"}, "fp")
	if err != nil {
		t.Fatal(err)
	}
	if !second.FirstSeen.Equal(first.FirstSeen) {
		t.Fatalf("FirstSeen 应保持不变")
	}
	if second.PublicKey != "ssh-ed25519 KEY" {
		t.Fatalf("公钥应保留，得到 %q", second.PublicKey)
	}

	// 重新打开后仍在
	r2, err := Open(filepath.Join(dir, "agents.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r2.Get("abcd1234"); !ok {
		t.Fatal("登记信息应持久化")
	}
}

func TestStatusIsInMemoryOnly(t *testing.T) {
	dir := t.TempDir()
	r, _ := Open(filepath.Join(dir, "agents.json"))
	r.SetStatus(Status{AgentID: "x", SSHOK: true, Sites: []SiteStatus{{Slug: "oa", State: "running"}}})

	s, ok := r.StatusOf("x")
	if !ok || !s.SSHOK || len(s.Sites) != 1 {
		t.Fatalf("状态应可读: %+v", s)
	}

	r2, _ := Open(filepath.Join(dir, "agents.json"))
	if _, ok := r2.StatusOf("x"); ok {
		t.Fatal("心跳状态不应持久化")
	}
}

func TestPublicKeysSkipEmpty(t *testing.T) {
	r, _ := Open(filepath.Join(t.TempDir(), "agents.json"))
	_, _ = r.Register(Agent{ID: "a1", PublicKey: "ssh-ed25519 AAA"}, "")
	_, _ = r.Register(Agent{ID: "a2", PublicKey: ""}, "")

	keys := r.PublicKeys()
	if len(keys) != 1 || keys[0].ID != "a1" {
		t.Fatalf("应只返回有公钥的 agent: %+v", keys)
	}

	// Windows 上 os.Chmod 只映射只读位，权限断言只在类 Unix 上做
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(filepath.Join(filepath.Dir(r.path), "agents.json"))
		if err == nil && fi.Mode().Perm()&0o044 != 0 {
			t.Fatalf("agents.json 权限过宽: %v", fi.Mode())
		}
	}
}

func TestRegisterWritesValidJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agents.json")
	r, _ := Open(path)
	_, _ = r.Register(Agent{ID: "zz", Label: "含中文", PublicKey: "ssh-ed25519 AAA"}, "")

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"schemaVersion": 1`) {
		t.Fatalf("缺少 schemaVersion: %s", b)
	}
	if !strings.Contains(string(b), "含中文") {
		t.Fatalf("中文应原样写入 UTF-8: %s", b)
	}
}
