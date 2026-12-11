// Package entry 维护「一个缓存对象」的运行时状态。
//
// 它是唯一可变状态：worker 只通过写入方法改它，server 只通过 Snapshot/Reader 读它。
// 不依赖任何同工程包。
package entry

import (
	"context"
	"io"
	"os"
	"sync"
	"time"

	"github.com/lucas-sw/prism/pkg/httpproxy/contract"
)

// State / Snapshot 的公共契约在 contract 包；这里保留别名便于调用方使用。
type State = contract.State

const (
	StateNew       = contract.StateNew
	StateFetching  = contract.StateFetching
	StateRetrying  = contract.StateRetrying
	StateStreaming = contract.StateStreaming
	StateReady     = contract.StateReady
	StateFailed    = contract.StateFailed
)

type Snapshot = contract.Snapshot

// Entry 是一个缓存对象的唯一可变状态。
type Entry struct {
	Key string

	mu   sync.Mutex
	cond *sync.Cond
	snap Snapshot
	file *os.File
}

var _ contract.Entry = (*Entry)(nil)

// New 创建状态。
func New(key string) *Entry {
	e := &Entry{Key: key, snap: Snapshot{Key: key, Size: -1}}
	e.cond = sync.NewCond(&e.mu)
	return e
}

// Snapshot 读取一致状态。
func (e *Entry) Snapshot() Snapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.snap
}

// Wait 阻塞到「有第一个字节」「Ready」「Failed」或 ctx 取消。
func (e *Entry) Wait(ctx context.Context) error {
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-ctx.Done():
			e.mu.Lock()
			e.cond.Broadcast()
			e.mu.Unlock()
		case <-stop:
		}
	}()

	e.mu.Lock()
	defer e.mu.Unlock()
	for e.snap.Written == 0 && e.snap.State != StateReady && e.snap.State != StateFailed {
		if err := ctx.Err(); err != nil {
			return err
		}
		e.cond.Wait()
	}
	if e.snap.Err != nil {
		return e.snap.Err
	}
	return ctx.Err()
}

// Begin 进入下载态。
func (e *Entry) Begin() {
	e.mu.Lock()
	e.snap.State = StateFetching
	e.mu.Unlock()
	e.cond.Broadcast()
}

// Retrying 标记第 n 次重试。
func (e *Entry) Retrying(attempt int) {
	e.mu.Lock()
	e.snap.State = StateRetrying
	e.mu.Unlock()
	e.cond.Broadcast()
}

// SetSize 记录源站大小与 ETag。
func (e *Entry) SetSize(size int64, etag string) {
	e.mu.Lock()
	e.snap.Size = size
	if etag != "" {
		e.snap.ETag = etag
	}
	if e.snap.State != StateFailed {
		e.snap.State = StateStreaming
	}
	e.mu.Unlock()
	e.cond.Broadcast()
}

// SetFile 交出可读句柄（含续传起点）。
func (e *Entry) SetFile(f *os.File, written int64) {
	e.mu.Lock()
	if e.file != nil && e.file != f {
		_ = e.file.Close()
	}
	e.file = f
	e.snap.Written = written
	e.mu.Unlock()
	e.cond.Broadcast()
}

// Wrote 记录一次写盘并唤醒读者。
func (e *Entry) Wrote(n int64) {
	e.mu.Lock()
	e.snap.Written += n
	if e.snap.Size >= 0 && e.snap.Written > e.snap.Size {
		e.snap.Written = e.snap.Size
	}
	e.mu.Unlock()
	e.cond.Broadcast()
}

// Done 完成。
func (e *Entry) Done(f *os.File, size int64) {
	e.mu.Lock()
	if e.file != nil && e.file != f {
		_ = e.file.Close()
	}
	e.file = f
	e.snap.Written = size
	e.snap.Size = size
	e.snap.State = StateReady
	e.snap.Err = nil
	e.mu.Unlock()
	e.cond.Broadcast()
}

// Fail 最终失败：状态置 Failed，所有读者拿到同一个错误。
func (e *Entry) Fail(err error) {
	e.mu.Lock()
	e.snap.State = StateFailed
	e.snap.Err = err
	e.snap.Since = time.Now()
	e.mu.Unlock()
	e.cond.Broadcast()
}

// Reset 清空进度（内容变化/不支持续传时）。
func (e *Entry) Reset() {
	e.mu.Lock()
	e.snap.Written = 0
	e.snap.Size = -1
	e.snap.State = StateFetching
	e.mu.Unlock()
	e.cond.Broadcast()
}

// Revive 冷却结束后允许重新下载（保留 .part）。
func (e *Entry) Revive() {
	e.mu.Lock()
	if e.snap.State == StateFailed {
		e.snap.State = StateNew
		e.snap.Err = nil
	}
	e.mu.Unlock()
	e.cond.Broadcast()
}

// Close 关闭 Entry 持有的文件句柄（幂等）。
func (e *Entry) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.file == nil {
		return nil
	}
	err := e.file.Close()
	e.file = nil
	return err
}

// Reader 返回从 off 到 end 的读者；end=-1 表示到文件尾。
func (e *Entry) Reader(off, end int64) io.Reader {
	return &tailReader{e: e, off: off, end: end}
}
