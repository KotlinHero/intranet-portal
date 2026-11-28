// Package audit 记录"谁在什么时候改了哪个站点"。
//
// 只记变更，不记每个 HTTP 请求：1–2 个用户的场景，请求日志没有价值，
// 出事时要查的是"这条站点记录是谁加的/什么时候停用的"。
package audit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Entry 是一行 JSONL。
type Entry struct {
	Time   time.Time         `json:"time"`
	Actor  string            `json:"actor"`  // 来自 CF Access 的邮箱头；取不到就是 unknown
	Action string            `json:"action"` // site.create / site.update / site.delete
	Slug   string            `json:"slug"`
	Detail map[string]string `json:"detail,omitempty"`
	IP     string            `json:"ip,omitempty"`
}

// Log 是追加写的 JSONL 文件。
type Log struct {
	path string

	mu sync.Mutex
}

// Open 打开（或创建）审计文件。
func Open(path string) (*Log, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	return &Log{path: path}, f.Close()
}

// Record 追加一条记录。写失败只返回错误，不 panic —— 审计不能拖垮主流程。
func (l *Log) Record(e Entry) error {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()

	if _, err := f.Write(append(b, '\n')); err != nil {
		return err
	}
	return f.Sync()
}

// Tail 返回最后 n 条记录（给未来的"活动"页面用；M1 先只提供写入）。
func (l *Log) Tail(n int) ([]Entry, error) {
	b, err := os.ReadFile(l.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var all []Entry
	start := 0
	for i := 0; i <= len(b); i++ {
		if i == len(b) || b[i] == '\n' {
			if i > start {
				var e Entry
				if err := json.Unmarshal(b[start:i], &e); err == nil {
					all = append(all, e)
				}
			}
			start = i + 1
		}
	}
	if n > 0 && len(all) > n {
		all = all[len(all)-n:]
	}
	return all, nil
}
