// Package worker 从上游把字节搬到 .part，并在失败时按 3 次尝试重试。
//
// 依赖 L3 entry、L5 store、L4.5 fetch、横切 observe。
package worker

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/lucas-sw/prism/pkg/httpproxy/contract"
)

// Attempts 是固定尝试次数（不暴露配置）。
const Attempts = 3

// Worker 执行单个 key 的下载。
type Worker struct {
	Key   string
	Entry contract.EntryWriter
	Store contract.Store
	Fetch contract.Fetcher
	Obs   contract.Observer
	Ctr   contract.Metrics
}

// transition 执行一次状态修改并上报状态迁移。
func (w *Worker) transition(fn func()) {
	from := w.Entry.Snapshot().State
	fn()
	to := w.Entry.Snapshot().State
	if from != to && w.Obs != nil {
		w.Obs.State(contract.StateEvent{Key: w.Key, From: from.String(), To: to.String()})
	}
}

// Run 最多尝试 Attempts 次；全部失败则 Entry.Fail(err)。
func (w *Worker) Run(ctx context.Context) {
	var last error
	for i := 1; i <= Attempts; i++ {
		if i > 1 {
			w.transition(func() { w.Entry.Retrying(i) })
			select {
			case <-time.After(BackoffFn(i)):
			case <-ctx.Done():
				w.finish(ctx.Err())
				return
			}
		}
		err := w.attempt(ctx)
		if err == nil {
			return
		}
		last = err
		if !Retryable(err) || ctx.Err() != nil {
			break
		}
	}
	w.finish(last)
}

// finish 记录失败并广播。
func (w *Worker) finish(err error) {
	if w.Ctr != nil {
		w.Ctr.AddFailed()
	}
	w.transition(func() { w.Entry.Fail(err) })
}

// attempt 是一次完整尝试（握手 + 收流 + 提交）。
func (w *Worker) attempt(ctx context.Context) error {
	w.transition(w.Entry.Begin)

	// 已有完整 .bin：直接复用（进程重启后也能命中缓存）。
	if f, size, etag, ok := w.reuse(); ok {
		w.transition(func() { w.Entry.SetSize(size, etag) })
		w.Entry.SetFile(f, size)
		w.transition(func() { w.Entry.Done(f, size) })
		return nil
	}

	p, err := w.Store.OpenPart(w.Key)
	if err != nil {
		return Local(err)
	}
	written := p.Size

	obj, err := w.Fetch.Open(ctx, w.Key, written)
	if err != nil {
		return err
	}
	if w.Ctr != nil {
		w.Ctr.AddFetch()
	}
	defer obj.Body.Close()

	// 上游不支持续传（回了 200）：清空重下。
	if obj.Start != written {
		if err := w.Store.TruncatePart(w.Key); err != nil {
			return Local(err)
		}
		if err := p.File.Truncate(0); err != nil {
			return Local(err)
		}
		written = 0
		w.transition(w.Entry.Reset)
	}

	w.transition(func() { w.Entry.SetSize(obj.Size, obj.ETag) })
	w.Entry.SetFile(p.File, written)

	start := time.Now()
	buf := make([]byte, 64<<10)
	for {
		n, rerr := obj.Body.Read(buf)
		if n > 0 {
			if _, werr := p.File.WriteAt(buf[:n], written); werr != nil {
				return Local(fmt.Errorf("write part: %w", werr))
			}
			written += int64(n)
			w.Entry.Wrote(int64(n))
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return fmt.Errorf("%w: read upstream: %v", contract.ErrTransient, rerr)
		}
	}

	if obj.Size >= 0 && written != obj.Size {
		return fmt.Errorf("%w: short read: got %d, want %d", contract.ErrTransient, written, obj.Size)
	}

	if err := w.Store.Commit(w.Key, written, obj.ETag); err != nil {
		return Local(err)
	}
	w.transition(func() { w.Entry.Done(p.File, written) })
	if w.Obs != nil {
		w.Obs.Fetch(contract.FetchEvent{
			Key: w.Key, Attempt: 1, Status: 200,
			Bytes: written, Dur: time.Since(start),
		})
	}
	return nil
}

// reuse 检查是否已有完整 .bin，返回只读句柄（进程重启后也能命中缓存）。
func (w *Worker) reuse() (*os.File, int64, string, bool) {
	bin := w.Store.ObjectPath(w.Key, ".bin")
	st, err := os.Stat(bin)
	if err != nil || st.Size() <= 0 {
		return nil, 0, "", false
	}
	f, err := os.Open(bin)
	if err != nil {
		return nil, 0, "", false
	}
	etag := ""
	if m, ok, err := w.Store.Meta(w.Key); err == nil && ok {
		etag = m.ETag
	}
	return f, st.Size(), etag, true
}
