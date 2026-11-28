// Package probe 用"真的去连一下"来判断站点是否在线。
//
// 判据是 A 上 127.0.0.1:<localPort> 有没有人在听 —— 这比 agent 自报更可信：
// agent 说"我起来了"但 ssh 没绑上端口的情况是存在的。
package probe

import (
	"net"
	"strconv"
	"sync"
	"time"
)

// Status 是一次探活结果。
type Status struct {
	Up        bool      `json:"up"`
	LatencyMs int64     `json:"latencyMs"`
	CheckedAt time.Time `json:"checkedAt"`
	Error     string    `json:"error,omitempty"`
}

type entry struct {
	status  Status
	expires time.Time
}

// Checker 带短缓存，避免每次打开导航页打一串 TCP 连接。
type Checker struct {
	ttl     time.Duration
	timeout time.Duration

	mu    sync.Mutex
	cache map[int]entry
}

// New 构造 Checker。ttl 建议 3s，timeout 建议 800ms。
func New(ttl, timeout time.Duration) *Checker {
	return &Checker{ttl: ttl, timeout: timeout, cache: map[int]entry{}}
}

// Get 返回端口探活结果（命中缓存则直接返回）。
func (c *Checker) Get(port int) Status {
	now := time.Now()

	c.mu.Lock()
	if e, ok := c.cache[port]; ok && now.Before(e.expires) {
		c.mu.Unlock()
		return e.status
	}
	c.mu.Unlock()

	st := c.dial(port)
	st.CheckedAt = now

	c.mu.Lock()
	c.cache[port] = entry{status: st, expires: now.Add(c.ttl)}
	c.mu.Unlock()
	return st
}

// Forget 清掉某个端口的缓存（站点被删/端口变化时用）。
func (c *Checker) Forget(port int) {
	c.mu.Lock()
	delete(c.cache, port)
	c.mu.Unlock()
}

// Reset 清空全部缓存。
func (c *Checker) Reset() {
	c.mu.Lock()
	c.cache = map[int]entry{}
	c.mu.Unlock()
}

func (c *Checker) dial(port int) Status {
	start := time.Now()
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), c.timeout)
	lat := time.Since(start).Milliseconds()
	if err != nil {
		return Status{Up: false, LatencyMs: lat, Error: "端口未监听"}
	}
	_ = conn.Close()
	return Status{Up: true, LatencyMs: lat}
}
