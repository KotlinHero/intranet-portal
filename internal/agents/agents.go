// Package agents 管理"站点机"（agent）的登记信息与运行状态。
//
// 只持久化登记信息（id / 公钥 / 首次上线时间）；每 30 秒一次的心跳状态放内存，
// 避免频繁写盘。portal 重启后 agent 会在下一次心跳里补上。
package agents

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// SchemaVersion 是登记文件格式版本。
const SchemaVersion = 1

// Agent 是一台站点机的登记信息。
type Agent struct {
	ID          string    `json:"id"`          // 由 MachineGuid 派生的 8 位 hex
	Label       string    `json:"label"`       // 主机名，仅展示
	Fingerprint string    `json:"fingerprint"` // 用于识别"克隆镜像撞 ID"
	PublicKey   string    `json:"publicKey"`   // OpenSSH 格式，写进 A 的 authorized_keys
	FirstSeen   time.Time `json:"firstSeen"`
	Version     string    `json:"version,omitempty"`
	RemoteAddr  string    `json:"remoteAddr,omitempty"`
}

// Status 是一次心跳带来的运行态（不持久化）。
type Status struct {
	AgentID  string       `json:"agentId"`
	Version  string       `json:"version"`
	Arch     string       `json:"arch,omitempty"` // 处理器架构：决定下发哪个更新包
	SSHOK    bool         `json:"sshOk"`
	LastSeen time.Time    `json:"lastSeen"`
	Remote   string       `json:"remote,omitempty"`
	Sites    []SiteStatus `json:"sites,omitempty"`
}

// SiteStatus 是单条隧道的状态。
type SiteStatus struct {
	Slug      string `json:"slug"`
	State     string `json:"state"` // starting|running|degraded|failed|stopped
	Since     string `json:"since,omitempty"`
	LastError string `json:"lastError,omitempty"`
}

type file struct {
	SchemaVersion int     `json:"schemaVersion"`
	Agents        []Agent `json:"agents"`
}

// Registry 是登记表 + 内存态。
type Registry struct {
	path string

	mu     sync.RWMutex
	agents map[string]Agent
	status map[string]Status
}

// Open 打开（或创建）登记表。
func Open(path string) (*Registry, error) {
	r := &Registry{path: path, agents: map[string]Agent{}, status: map[string]Status{}}

	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return r, nil
		}
		return nil, err
	}
	var f file
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("解析 %s 失败: %w", path, err)
	}
	if f.SchemaVersion > SchemaVersion {
		return nil, fmt.Errorf("agents.json 版本 %d 高于程序支持的 %d", f.SchemaVersion, SchemaVersion)
	}
	for _, a := range f.Agents {
		r.agents[a.ID] = a
	}
	return r, nil
}

// ErrConflict 表示该 agentId 已被另一台机器占用（常见于克隆镜像）。
var ErrConflict = fmt.Errorf("agentId 冲突")

// Register 登记或更新一台 agent。
//
// 冲突判定：同一个 ID 但指纹不同 → 认为两台机器撞了 ID（Windows 镜像克隆），
// 直接拒绝并要求运维用 --agent-id 指定一个唯一名字，避免两台机器抢同一批站点。
func (r *Registry) Register(a Agent, fingerprint string) (Agent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if existed, ok := r.agents[a.ID]; ok {
		if existed.Fingerprint != "" && fingerprint != "" && existed.Fingerprint != fingerprint {
			return Agent{}, ErrConflict
		}
		a.FirstSeen = existed.FirstSeen
		a.Fingerprint = firstNonEmpty(fingerprint, existed.Fingerprint)
		a.PublicKey = firstNonEmpty(a.PublicKey, existed.PublicKey)
		if a.FirstSeen.IsZero() {
			a.FirstSeen = time.Now()
		}
	} else if a.FirstSeen.IsZero() {
		a.FirstSeen = time.Now()
	}

	r.agents[a.ID] = a
	if err := r.persistLocked(); err != nil {
		return Agent{}, err
	}
	return a, nil
}

// SetStatus 记录一次心跳。
//
// Arch 只由 desired/status 之一带来：旧版 agent 不上报 arch，心跳里是空串，
// 这里不能把已经记下的架构冲掉。
func (r *Registry) SetStatus(s Status) {
	s.LastSeen = time.Now()
	r.mu.Lock()
	if s.Arch == "" {
		if prev, ok := r.status[s.AgentID]; ok {
			s.Arch = prev.Arch
		}
	}
	r.status[s.AgentID] = s
	r.mu.Unlock()
}

// NoteArch 记录 agent 的处理器架构（来自 desired 的 arch 参数）。
// 只更新已登记 agent 的运行态，不会把它伪造成"在线"（LastSeen 保持原值）。
func (r *Registry) NoteArch(id, arch string) {
	arch = strings.TrimSpace(arch)
	if id == "" || arch == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.agents[id]; !ok {
		return
	}
	st, ok := r.status[id]
	if ok && st.Arch == arch {
		return
	}
	st.AgentID = id
	st.Arch = arch
	r.status[id] = st
}

// Get 返回登记信息。
func (r *Registry) Get(id string) (Agent, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.agents[id]
	return a, ok
}

// List 返回全部登记信息（按 ID 排序）。
func (r *Registry) List() []Agent {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Agent, 0, len(r.agents))
	for _, a := range r.agents {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// StatusOf 返回某台 agent 的最近心跳。
func (r *Registry) StatusOf(id string) (Status, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.status[id]
	return s, ok
}

// AllStatus 返回全部心跳快照。
func (r *Registry) AllStatus() map[string]Status {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]Status, len(r.status))
	for k, v := range r.status {
		out[k] = v
	}
	return out
}

// PublicKeys 返回所有已登记的公钥（写 authorized_keys 用）。
func (r *Registry) PublicKeys() []Agent {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Agent, 0, len(r.agents))
	for _, a := range r.agents {
		if strings.TrimSpace(a.PublicKey) != "" {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (r *Registry) persistLocked() error {
	f := file{SchemaVersion: SchemaVersion, Agents: make([]Agent, 0, len(r.agents))}
	for _, a := range r.agents {
		f.Agents = append(f.Agents, a)
	}
	sort.Slice(f.Agents, func(i, j int) bool { return f.Agents[i].ID < f.Agents[j].ID })

	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(r.path, append(b, '\n'), 0o600)
}

func writeAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".agents-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)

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
	if err := os.Chmod(name, perm); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
