package contract

import (
	"context"
	"errors"
	"io"
	"time"
)

var (
	ErrNotFound  = errors.New("httpproxy: upstream not found")
	ErrForbidden = errors.New("httpproxy: upstream forbidden")
	ErrTransient = errors.New("httpproxy: upstream transient")
)

// Object 是上游对象的一次读取视图。
type Object struct {
	Body    io.ReadCloser
	Size    int64 // -1 表示未知
	Start   int64 // 实际起点，可能小于请求的 offset
	ETag    string
	ModTime time.Time
}

// Fetcher 是上游驱动。
type Fetcher interface {
	Open(ctx context.Context, key string, offset int64) (*Object, error)
	Close() error
}

// Rooted 是可选能力：本地目录驱动暴露根路径。
type Rooted interface {
	Root() string
}
