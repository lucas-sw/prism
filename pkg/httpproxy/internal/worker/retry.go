package worker

import (
	"errors"
	"math/rand"
	"time"

	"github.com/lucas-sw/prism/pkg/httpproxy/internal/fetch"
)

// 固定退避参数。
const (
	backoffBase = 1 * time.Second
	backoffMax  = 5 * time.Second
)

// Retryable 判断错误是否值得再试。
func Retryable(err error) bool {
	return err != nil && errors.Is(err, fetch.ErrTransient)
}

// Backoff 返回第 n 次重试前的等待时间（带抖动）。
func Backoff(n int) time.Duration {
	d := backoffBase
	for i := 1; i < n; i++ {
		d *= 2
		if d >= backoffMax {
			d = backoffMax
			break
		}
	}
	return d + time.Duration(rand.Int63n(int64(d/4)))
}

// BackoffFn 便于测试替换（生产 = Backoff）。
var BackoffFn = Backoff

// localError 是本地错误（不重试）。
type localError struct{ err error }

// Local 包装本地错误。
func Local(err error) error { return &localError{err: err} }

func (e *localError) Error() string { return e.err.Error() }
func (e *localError) Unwrap() error { return e.err }
