package agentapi

import (
	"context"
	"sync"
	"time"
)

// Notifier 是长轮询的"变更广播"：revision 变化时唤醒所有等待者。
//
// 用法：客户端带 revision=N 请求；若 N == 当前值就等在这里，
// 一旦 Bump() 被调用（网页改了清单）立刻返回，隧道启动延迟从 30s 降到 ~0。
type Notifier struct {
	mu sync.Mutex
	ch chan struct{}
}

// NewNotifier 构造 Notifier。
func NewNotifier() *Notifier {
	return &Notifier{ch: make(chan struct{})}
}

// Bump 广播一次变更（关掉旧 channel 并换新的，唤醒全部等待者）。
func (n *Notifier) Bump() {
	n.mu.Lock()
	close(n.ch)
	n.ch = make(chan struct{})
	n.mu.Unlock()
}

// Wait 阻塞到 revision 变化或 ctx 结束，返回最终的 revision。
//
// current 是取当前 revision 的函数（避免 Notifier 自己维护一份而与 store 不一致）。
func (n *Notifier) Wait(ctx context.Context, after int64, current func() int64) int64 {
	for {
		if rev := current(); rev != after {
			return rev
		}

		n.mu.Lock()
		ch := n.ch
		n.mu.Unlock()

		// 拿 channel 与判断 revision 之间可能有竞态：再判一次。
		if rev := current(); rev != after {
			return rev
		}

		select {
		case <-ctx.Done():
			return current()
		case <-ch:
		}
	}
}

// WaitTimeout 是 Wait 的超时封装，便于测试。
func (n *Notifier) WaitTimeout(after int64, timeout time.Duration, current func() int64) int64 {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return n.Wait(ctx, after, current)
}
