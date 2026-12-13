package sites

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	good := Site{Slug: "demo", Name: "卫生系统", Target: "192.168.1.10:8080", LocalPort: 20011, EntryPath: "/demo/index.html"}
	if err := Validate([]Site{good}); err != nil {
		t.Fatalf("合法清单被拒绝: %v", err)
	}

	cases := []struct {
		name string
		site Site
	}{
		{"slug 大写", Site{Slug: "Demo", Name: "x", Target: "a:1", LocalPort: 20011}},
		{"slug 以中划线结尾", Site{Slug: "demo-", Name: "x", Target: "a:1", LocalPort: 20011}},
		{"端口越界", Site{Slug: "demo", Name: "x", Target: "a:1", LocalPort: 22}},
		{"target 无端口", Site{Slug: "demo", Name: "x", Target: "192.168.1.10", LocalPort: 20011}},
		{"entryPath 不是绝对路径", Site{Slug: "demo", Name: "x", Target: "a:1", LocalPort: 20011, EntryPath: "index.html"}},
		{"名称为空", Site{Slug: "demo", Name: "  ", Target: "a:1", LocalPort: 20011}},
		{"CSP 带换行（响应头注入）", Site{Slug: "demo", Name: "x", Target: "a:1", LocalPort: 20011, CSP: "img-src 'self'\r\nX-Evil: 1"}},
		{"CSP 超长", Site{Slug: "demo", Name: "x", Target: "a:1", LocalPort: 20011, CSP: strings.Repeat("a", maxCSPLen+1)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := Validate([]Site{c.site}); err == nil {
				t.Fatalf("非法配置被接受: %+v", c.site)
			}
		})
	}
}

func TestValidateDuplicates(t *testing.T) {
	a := Site{Slug: "a", Name: "a", Target: "h:1", LocalPort: 20011}
	b := Site{Slug: "a", Name: "b", Target: "h:2", LocalPort: 20012}
	if err := Validate([]Site{a, b}); err == nil {
		t.Fatal("重复 slug 未被拒绝")
	}
	c := Site{Slug: "c", Name: "c", Target: "h:3", LocalPort: 20011}
	if err := Validate([]Site{a, c}); err == nil {
		t.Fatal("重复端口未被拒绝")
	}
}

// 合法的 CSP 不能被拒：老系统的策略字符串里大量单引号和分号。
func TestValidateAcceptsCSP(t *testing.T) {
	site := Site{Slug: "demo", Name: "x", Target: "192.168.1.10:8080", LocalPort: 20011,
		CSP: "script-src 'self' 'unsafe-inline' 'unsafe-eval' http://localhost:8000; img-src 'self' data: blob:"}
	if err := Validate([]Site{site}); err != nil {
		t.Fatalf("合法 CSP 被拒绝: %v", err)
	}
}

func TestStoreReloadAndSave(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sites.json")

	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if len(s.List()) != 0 {
		t.Fatalf("初始清单应为空")
	}

	if err := s.Save([]Site{{Slug: "demo", Name: "卫生", Target: "h:1", LocalPort: 20011, Enabled: true}}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if got, ok := s.BySlug("DEMO"); !ok || got.Slug != "demo" {
		t.Fatalf("BySlug 应大小写不敏感: %+v %v", got, ok)
	}

	// 模拟外部编辑后热加载
	if err := os.WriteFile(path, []byte(`{"schemaVersion":1,"sites":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := s.ReloadIfChanged()
	if err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if !changed || len(s.List()) != 0 {
		t.Fatalf("热加载未生效: changed=%v n=%d", changed, len(s.List()))
	}
}

func TestSaveIsAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sites.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Save([]Site{{Slug: "a", Name: "a", Target: "h:1", LocalPort: 20011}}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".tmp" {
			t.Fatalf("残留临时文件: %s", e.Name())
		}
	}
}
