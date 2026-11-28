package agentdist

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.3.0", "0.2.9", 1},
		{"0.2.0", "0.2.0", 0},
		{"0.2.0", "0.2.1", -1},
		{"v0.3.0", "0.3.0", 0},
		{"0.3.0", "0.3.0-m2", 1}, // 正式版比预发布新
		{"0.3.0-m2", "0.3.0-m1", 1},
		{"1.0", "0.9.9", 1},
		{"0.3.0+build5", "0.3.0", 0},
	}
	for _, c := range cases {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("CompareVersions(%q,%q)=%d，期望 %d", c.a, c.b, got, c.want)
		}
	}
}

func TestLatestPicksHighestPerArch(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(Filename("0.2.0", "amd64"), "old-amd64")
	write(Filename("0.3.1", "amd64"), "new-amd64")
	write(Filename("0.3.0", "386"), "x86")
	write("README.txt", "忽略我")

	s := New(dir)

	amd, ok := s.Latest("amd64")
	if !ok || amd.Version != "0.3.1" {
		t.Fatalf("amd64 应取 0.3.1，得到 %+v ok=%v", amd, ok)
	}
	if amd.Size != int64(len("new-amd64")) {
		t.Fatalf("size 不符: %d", amd.Size)
	}
	if len(amd.SHA256) != 64 {
		t.Fatalf("sha256 长度应为 64: %q", amd.SHA256)
	}

	x86, ok := s.Latest("386")
	if !ok || x86.Version != "0.3.0" {
		t.Fatalf("386 应取 0.3.0，得到 %+v", x86)
	}

	if _, ok := s.Latest("arm64"); ok {
		t.Fatal("没有 arm64 产物时应返回 false")
	}

	if all := s.All(); len(all) != 2 {
		t.Fatalf("应有 2 个架构，得到 %d", len(all))
	}
}

func TestLatestSeesNewFileWithoutRestart(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	if _, ok := s.Latest("amd64"); ok {
		t.Fatal("空目录不应有产物")
	}

	if err := os.WriteFile(filepath.Join(dir, Filename("0.4.0", "amd64")), []byte("bin"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 目录 mtime 精度问题：显式往后挪一秒，确保 refresh 能看到变化
	now := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(dir, now, now)

	if a, ok := s.Latest("amd64"); !ok || a.Version != "0.4.0" {
		t.Fatalf("拷入新文件后应能发现，得到 %+v ok=%v", a, ok)
	}
}

func TestMissingDirIsNotAnError(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "nope"))
	if _, ok := s.Latest("amd64"); ok {
		t.Fatal("目录不存在时应返回 false")
	}
	if len(s.All()) != 0 {
		t.Fatal("目录不存在时应为空")
	}
}
