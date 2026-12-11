// Package contract 是 httpproxy 的公共契约：只放接口和值对象。
package contract

import (
	"context"
	"io"
	"os"
	"time"
)

// State 是单个缓存对象的生命周期。
type State int

const (
	StateNew State = iota
	StateFetching
	StateRetrying
	StateStreaming
	StateReady
	StateFailed
)

func (s State) String() string {
	switch s {
	case StateNew:
		return "new"
	case StateFetching:
		return "fetching"
	case StateRetrying:
		return "retrying"
	case StateStreaming:
		return "streaming"
	case StateReady:
		return "ready"
	case StateFailed:
		return "failed"
	default:
		return "unknown"
	}
}

// Snapshot 是给 HTTP 层和观测层读的一致性快照。
type Snapshot struct {
	Key     string
	Written int64
	Size    int64 // -1 表示未知
	ETag    string
	State   State
	Err     error
	Since   time.Time
}

// EntryReader 是 server 需要的只读能力。
type EntryReader interface {
	Wait(ctx context.Context) error
	Snapshot() Snapshot
	Reader(off, end int64) io.Reader
}

// EntryWriter 是 worker 需要的写入能力。
type EntryWriter interface {
	Snapshot() Snapshot
	Begin()
	Retrying(attempt int)
	SetSize(size int64, etag string)
	SetFile(f *os.File, written int64)
	Wrote(n int64)
	Done(f *os.File, size int64)
	Fail(err error)
	Reset()
	Revive()
}

// Entry 是完整生命周期。
type Entry interface {
	EntryReader
	EntryWriter
	Close() error
}
