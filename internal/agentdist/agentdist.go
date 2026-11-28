// Package agentdist 管理"给 agent 自动更新用的二进制"。
//
// 约定：把编译产物放进 <DATA_DIR>/agent/，文件名带版本和架构：
//
//	intranet-agent-0.3.1-windows-amd64.exe
//	intranet-agent-0.3.1-windows-386.exe
//
// portal 启动/请求时扫描目录，按语义版本挑每个架构的最新一个，并算好 sha256。
// 这样发布新版本 = 拷一个文件进去，不用改配置、不用重启。
package agentdist

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 文件名形状：intranet-agent-<version>-windows-<arch>.exe
var nameRe = regexp.MustCompile(`^intranet-agent-(?P<version>[0-9A-Za-z.\-+]+)-windows-(?P<arch>[0-9a-z]+)\.exe$`)

// Artifact 是一个可下发的二进制。
type Artifact struct {
	Version string
	Arch    string
	Path    string
	Size    int64
	SHA256  string
	ModTime time.Time
}

// Store 扫描目录并提供查询。
type Store struct {
	dir string

	mu    sync.Mutex
	cache map[string]Artifact // key: arch
	stamp time.Time
}

// New 构造 Store。dir 不存在时会按需创建。
func New(dir string) *Store {
	return &Store{dir: dir, cache: map[string]Artifact{}}
}

// Dir 返回二进制目录。
func (s *Store) Dir() string { return s.dir }

// Latest 返回某架构最新的产物。第二个返回值为 false 表示没有可用文件。
//
// 每次调用都会检查目录 mtime：拷入新文件后自动生效，无需重启。
func (s *Store) Latest(arch string) (Artifact, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked()
	a, ok := s.cache[arch]
	return a, ok
}

// All 返回每个架构的最新产物。
func (s *Store) All() []Artifact {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked()
	out := make([]Artifact, 0, len(s.cache))
	for _, a := range s.cache {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Arch < out[j].Arch })
	return out
}

func (s *Store) refreshLocked() {
	fi, err := os.Stat(s.dir)
	if err != nil {
		s.cache = map[string]Artifact{}
		s.stamp = time.Time{}
		return
	}
	if fi.ModTime().Equal(s.stamp) && len(s.cache) > 0 {
		return
	}

	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}

	best := map[string]Artifact{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := nameRe.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		version, arch := m[1], m[2]
		info, err := e.Info()
		if err != nil {
			continue
		}

		full := filepath.Join(s.dir, e.Name())
		sum, err := fileSHA256(full)
		if err != nil {
			continue
		}

		cand := Artifact{Version: version, Arch: arch, Path: full, Size: info.Size(), SHA256: sum, ModTime: info.ModTime()}
		if cur, ok := best[arch]; !ok || CompareVersions(version, cur.Version) > 0 {
			best[arch] = cand
		}
	}
	s.cache = best
	s.stamp = fi.ModTime()
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// CompareVersions 比较两个版本号：a>b 返回 1，相等 0，a<b 返回 -1。
//
// 只处理 `主.次.补丁[-后缀][+构建]`：后缀（如 -m2、-rc1）参与比较但不做语义解析，
// 没有后缀的版本视为比同号带后缀的新（0.3.0 > 0.3.0-rc1），够用即可。
func CompareVersions(a, b string) int {
	an, asuf := splitVersion(a)
	bn, bsuf := splitVersion(b)

	for i := 0; i < 3; i++ {
		var x, y int
		if i < len(an) {
			x = an[i]
		}
		if i < len(bn) {
			y = bn[i]
		}
		if x != y {
			if x > y {
				return 1
			}
			return -1
		}
	}

	switch {
	case asuf == bsuf:
		return 0
	case asuf == "":
		return 1
	case bsuf == "":
		return -1
	case asuf > bsuf:
		return 1
	default:
		return -1
	}
}

func splitVersion(v string) (nums []int, suffix string) {
	v = strings.TrimSpace(strings.TrimPrefix(v, "v"))
	if i := strings.IndexAny(v, "+"); i >= 0 {
		v = v[:i]
	}
	if i := strings.Index(v, "-"); i >= 0 {
		suffix = v[i+1:]
		v = v[:i]
	}
	for _, part := range strings.Split(v, ".") {
		if part == "" {
			continue
		}
		n, err := strconv.Atoi(part)
		if err != nil {
			nums = nil
			break
		}
		nums = append(nums, n)
	}
	return nums, suffix
}

// Filename 生成约定文件名（给发布脚本用）。
func Filename(version, arch string) string {
	return fmt.Sprintf("intranet-agent-%s-windows-%s.exe", version, arch)
}
