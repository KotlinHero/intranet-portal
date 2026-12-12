// Package agentupdate 保存"运维在网页上点一下，让某台 agent 立刻更新"的请求。
//
// 为什么不复用门户的全局 targetVersion：那表达的是"所有 agent 跟随最新"，
// 而且 agent 只在维护窗口（默认 02:00-05:00）里执行。手动更新需要一条
// 只针对某台 agent、并且跳过窗口的指令；请求要落盘，否则门户一重启就丢。
package agentupdate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// SchemaVersion 是持久化格式版本。
const SchemaVersion = 1

// TTL 是"已请求但一直没完成"的容忍时长：超过后网页标成超时（仍保留记录，方便重试）。
const TTL = 2 * time.Hour

const (
	// MaxAttempts 是一次手动更新最多下发几次。agent 下载失败时会在下一次心跳里
	// 再次拿到同一条指令，没有上限就会变成每 25 秒重下一次 8MB。
	MaxAttempts = 3
	// RetryCooldown 是两次下发之间的最小间隔（给慢链路上的下载留时间）。
	RetryCooldown = 10 * time.Minute
)

// Request 是发给某台 agent 的一次更新请求。
type Request struct {
	AgentID     string    `json:"agentId"`
	State       string    `json:"state"` // pending | done
	RequestedAt time.Time `json:"requestedAt"`
	RequestedBy string    `json:"requestedBy,omitempty"`
	// TargetVersion 在 agent 来拉期望状态时由门户按它的架构解析出来；
	// agent 上报的版本 >= 它就认为更新完成，请求自动清除。
	TargetVersion string    `json:"targetVersion,omitempty"`
	ResolvedAt    time.Time `json:"resolvedAt,omitempty"`
	// Attempts / SentAt 记录下发次数与最后一次下发时间：失败时按 10 分钟退避，
	// 最多 3 次，避免每 25 秒重下一个安装包。
	Attempts int       `json:"attempts,omitempty"`
	SentAt   time.Time `json:"sentAt,omitempty"`
}

// Expired 表示请求已经挂太久（agent 一直没来拉，或更新失败了）。
func (r Request) Expired(now time.Time) bool {
	return !r.RequestedAt.IsZero() && now.Sub(r.RequestedAt) > TTL
}

type file struct {
	SchemaVersion int       `json:"schemaVersion"`
	Requests      []Request `json:"requests"`
}

// Store 是落盘的更新请求表（一台 agent 最多一条）。
type Store struct {
	path string

	mu    sync.Mutex
	items map[string]Request
}

// Open 打开（或创建）请求文件；文件不存在时返回空表。
func Open(path string) (*Store, error) {
	s := &Store{path: path, items: map[string]Request{}}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}
	var f file
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("解析 %s 失败: %w", path, err)
	}
	if f.SchemaVersion > SchemaVersion {
		return nil, fmt.Errorf("agent_updates.json 版本 %d 高于程序支持的 %d", f.SchemaVersion, SchemaVersion)
	}
	for _, r := range f.Requests {
		if r.AgentID != "" {
			s.items[r.AgentID] = r
		}
	}
	return s, nil
}

// Put 写入（或覆盖）一台 agent 的请求。
func (s *Store) Put(r Request) error {
	if s == nil {
		return fmt.Errorf("更新请求表未启用")
	}
	if r.AgentID == "" {
		return fmt.Errorf("agentId 为空")
	}
	if r.State == "" {
		r.State = "pending"
	}
	if r.RequestedAt.IsZero() {
		r.RequestedAt = time.Now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[r.AgentID] = r
	return s.persistLocked()
}

// Get 返回某台 agent 的请求。
func (s *Store) Get(agentID string) (Request, bool) {
	if s == nil {
		return Request{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.items[agentID]
	return r, ok
}

// Delete 清除某台 agent 的请求（已取消 / 已完成）。
func (s *Store) Delete(agentID string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.items[agentID]; !ok {
		return nil
	}
	delete(s.items, agentID)
	return s.persistLocked()
}

// List 返回全部请求（按 agentId 排序）。
func (s *Store) List() []Request {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Request, 0, len(s.items))
	for _, r := range s.items {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AgentID < out[j].AgentID })
	return out
}

func (s *Store) persistLocked() error {
	f := file{SchemaVersion: SchemaVersion, Requests: make([]Request, 0, len(s.items))}
	for _, r := range s.items {
		f.Requests = append(f.Requests, r)
	}
	sort.Slice(f.Requests, func(i, j int) bool { return f.Requests[i].AgentID < f.Requests[j].AgentID })

	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(s.path, append(b, '\n'), 0o600)
}

func writeAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".agent_updates-*.tmp")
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
