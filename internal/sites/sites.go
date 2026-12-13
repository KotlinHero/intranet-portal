// Package sites 管理站点清单（唯一真相）。
//
// M0 阶段清单是一个手工维护的 sites.json：
//
//	{ "schemaVersion": 1, "sites": [ { ... } ] }
//
// 读取带 mtime 检查，文件一改就热加载；写入走 temp + rename 原子替换（M1 起网页会写它）。
package sites

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// SchemaVersion 是当前清单格式版本。后续加字段时只做加法，并在这里升版本。
const SchemaVersion = 1

// 默认端口分配区间：20000–29999，避免与系统服务、其他转发的端口冲突。
// 可用 -port-min/-port-max 覆盖（本地验证或迁移历史端口时有用）。
const (
	MinPort = 20000
	MaxPort = 29999
)

var slugRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,18}[a-z0-9])?$`)

// Site 是一个内网网站在门户上的登记项。
type Site struct {
	ID        string            `json:"id,omitempty"`
	Slug      string            `json:"slug"`      // 决定域名 <slug>.<baseDomain> 与 A 上的监听端口
	Name      string            `json:"name"`      // 门户展示名
	Target    string            `json:"target"`    // 内网 host:port，仅 agent 使用，portal 不解析
	EntryPath string            `json:"entryPath"` // 卡片点击落到哪个路径
	LocalPort int               `json:"localPort"` // ssh -R 在 A 上绑定的端口
	AgentID   string            `json:"agentId"`   // 归属哪台站点机
	Enabled   bool              `json:"enabled"`
	Headers   map[string]string `json:"headers,omitempty"`  // 预留：附加请求头
	CSP       string            `json:"csp,omitempty"`      // 站点级 CSP，只作用于 HTML；空=不下发
	Reserved  *Reserved         `json:"reserved,omitempty"` // 预留：M1+ 的改写规则
}

// Reserved 是给以后留的位置（Location/Cookie 改写等），M0 不实现。
type Reserved struct {
	RewriteLocation *bool `json:"rewriteLocation,omitempty"`
}

// File 是 sites.json 的顶层结构。
type File struct {
	SchemaVersion int `json:"schemaVersion"`
	// Revision 每次写清单 +1。agent 用它做长轮询的比对基准（未变则挂起等待）。
	Revision int64  `json:"revision"`
	Sites    []Site `json:"sites"`
}

// Store 持有清单的内存副本，并发安全。
type Store struct {
	path    string
	portMin int
	portMax int

	mu       sync.RWMutex
	sites    []Site
	revision int64
	modTime  time.Time
	size     int64
}

// Open 打开（或初始化）清单文件。portRange 是可选的两个值 [min,max]，缺省用默认区间。
func Open(path string, portRange ...int) (*Store, error) {
	s := &Store{path: path, portMin: MinPort, portMax: MaxPort}
	if len(portRange) == 2 && portRange[0] > 0 && portRange[1] >= portRange[0] {
		s.portMin, s.portMax = portRange[0], portRange[1]
	}
	if err := s.reload(true); err != nil {
		return nil, err
	}
	return s, nil
}

// Path 返回清单文件路径。
func (s *Store) Path() string { return s.path }

// Revision 返回当前清单版本号（0 表示从未写过）。
func (s *Store) Revision() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.revision
}

// List 返回按 slug 排序的副本。
func (s *Store) List() []Site {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Site, len(s.sites))
	copy(out, s.sites)
	return out
}

// Enabled 只返回已启用的站点。
func (s *Store) Enabled() []Site {
	all := s.List()
	out := all[:0]
	for _, it := range all {
		if it.Enabled {
			out = append(out, it)
		}
	}
	return out
}

// BySlug 查找站点（大小写不敏感）。
func (s *Store) BySlug(slug string) (Site, bool) {
	slug = strings.ToLower(slug)
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, it := range s.sites {
		if it.Slug == slug {
			return it, true
		}
	}
	return Site{}, false
}

// ReloadIfChanged 检查文件 mtime/size，变化则重载。返回是否发生了重载。
func (s *Store) ReloadIfChanged() (bool, error) {
	st, err := os.Stat(s.path)
	if err != nil {
		return false, err
	}
	s.mu.RLock()
	same := st.ModTime().Equal(s.modTime) && st.Size() == s.size
	s.mu.RUnlock()
	if same {
		return false, nil
	}
	if err := s.reload(false); err != nil {
		return false, err
	}
	return true, nil
}

// Watch 周期性检查文件变化，变化时回调。用于 M0 的"改 JSON 即生效"。
func (s *Store) Watch(ctx context.Context, every time.Duration, onChange func()) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if changed, err := s.ReloadIfChanged(); err != nil {
				// 文件正在被编辑（写了一半）等情况：只告警，继续用旧内容。
				continue
			} else if changed && onChange != nil {
				onChange()
			}
		}
	}
}

func (s *Store) reload(createIfMissing bool) error {
	fi, err := os.Stat(s.path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if !createIfMissing {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
			return err
		}
		empty := File{SchemaVersion: SchemaVersion, Sites: []Site{}}
		b, _ := json.MarshalIndent(empty, "", "  ")
		if err := writeFileAtomic(s.path, append(b, '\n'), 0o644); err != nil {
			return err
		}
		if fi, err = os.Stat(s.path); err != nil {
			return err
		}
	}

	b, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	var f File
	if err := json.Unmarshal(b, &f); err != nil {
		return fmt.Errorf("解析 %s 失败: %w", s.path, err)
	}
	if f.SchemaVersion == 0 {
		f.SchemaVersion = SchemaVersion
	}
	if f.SchemaVersion > SchemaVersion {
		return fmt.Errorf("清单版本 %d 高于本程序支持的 %d，请升级 portal", f.SchemaVersion, SchemaVersion)
	}
	if err := ValidateRange(f.Sites, s.portMin, s.portMax); err != nil {
		return err
	}
	sort.Slice(f.Sites, func(i, j int) bool { return f.Sites[i].Slug < f.Sites[j].Slug })

	s.mu.Lock()
	s.sites = f.Sites
	s.revision = f.Revision
	s.modTime = fi.ModTime()
	s.size = fi.Size()
	s.mu.Unlock()
	return nil
}

// Save 原子写入整份清单（M1 起网页写清单时使用）。
func (s *Store) Save(list []Site) error {
	if err := ValidateRange(list, s.portMin, s.portMax); err != nil {
		return err
	}
	sorted := make([]Site, len(list))
	copy(sorted, list)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Slug < sorted[j].Slug })

	s.mu.RLock()
	rev := s.revision + 1
	s.mu.RUnlock()

	f := File{SchemaVersion: SchemaVersion, Revision: rev, Sites: sorted}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(s.path, append(b, '\n'), 0o644); err != nil {
		return err
	}
	fi, err := os.Stat(s.path)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.sites = sorted
	s.revision = rev
	s.modTime = fi.ModTime()
	s.size = fi.Size()
	s.mu.Unlock()
	return nil
}

// Mutate 以"读-改-写"的方式整体更新清单，并自动校验、bump revision。
// 回调里返回的新列表会被 ValidateRange 检查；失败则内存与磁盘都不变。
func (s *Store) Mutate(fn func(current []Site) ([]Site, error)) (int64, error) {
	s.mu.Lock()
	current := make([]Site, len(s.sites))
	copy(current, s.sites)
	s.mu.Unlock()

	next, err := fn(current)
	if err != nil {
		return s.Revision(), err
	}
	if err := s.Save(next); err != nil {
		return s.Revision(), err
	}
	return s.Revision(), nil
}

// Validate 用默认端口区间校验清单。
func Validate(list []Site) error { return ValidateRange(list, MinPort, MaxPort) }

// ValidateRange 校验清单的字段约束。任何一条不合法都整体拒绝，避免半坏状态。
func ValidateRange(list []Site, portMin, portMax int) error {
	seenSlug := map[string]bool{}
	seenPort := map[int]string{}
	for i, it := range list {
		where := fmt.Sprintf("sites[%d](%s)", i, it.Slug)
		if !slugRe.MatchString(it.Slug) {
			return fmt.Errorf("%s: slug 只能是小写字母/数字/中划线，1–20 位且不以中划线开头结尾", where)
		}
		if seenSlug[it.Slug] {
			return fmt.Errorf("%s: slug 重复", where)
		}
		seenSlug[it.Slug] = true

		if strings.TrimSpace(it.Name) == "" {
			return fmt.Errorf("%s: name 不能为空", where)
		}
		if it.LocalPort < portMin || it.LocalPort > portMax {
			return fmt.Errorf("%s: localPort 必须在 %d–%d", where, portMin, portMax)
		}
		if other, dup := seenPort[it.LocalPort]; dup {
			return fmt.Errorf("%s: localPort %d 与 %s 冲突", where, it.LocalPort, other)
		}
		seenPort[it.LocalPort] = it.Slug

		if err := ValidateTarget(it.Target); err != nil {
			return fmt.Errorf("%s: %v", where, err)
		}
		if it.EntryPath != "" && !strings.HasPrefix(it.EntryPath, "/") {
			return fmt.Errorf("%s: entryPath 必须以 / 开头", where)
		}
		if err := ValidateCSP(it.CSP); err != nil {
			return fmt.Errorf("%s: %v", where, err)
		}
	}
	return nil
}

// maxCSPLen 限制策略长度：够写一整套策略，又不至于被塞进整段垃圾。
const maxCSPLen = 4096

// ValidateCSP 校验站点级 CSP：不能带换行（否则就是响应头注入），并有长度上限。
func ValidateCSP(v string) error {
	if v == "" {
		return nil
	}
	if len(v) > maxCSPLen {
		return fmt.Errorf("csp 太长（上限 %d 字节）", maxCSPLen)
	}
	if strings.ContainsAny(v, "\r\n") {
		return fmt.Errorf("csp 不能包含换行")
	}
	return nil
}

// SplitHostPort 校验并拆分 host:port。
func SplitHostPort(v string) (string, string, error) {
	i := strings.LastIndex(v, ":")
	if i <= 0 || i == len(v)-1 {
		return "", "", fmt.Errorf("缺少端口: %q", v)
	}
	return v[:i], v[i+1:], nil
}

// writeFileAtomic 写 temp 再 rename，保证读者永远看到完整文件。
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".sites-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
