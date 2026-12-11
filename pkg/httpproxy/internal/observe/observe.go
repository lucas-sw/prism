// Package observe 实现观测计数；契约在 contract 包。
package observe

import (
	"sync/atomic"

	"github.com/lucas-sw/prism/pkg/httpproxy/contract"
)

// 公共契约别名，便于内部调用。
type Observer = contract.Observer
type RequestEvent = contract.RequestEvent
type FetchEvent = contract.FetchEvent
type StateEvent = contract.StateEvent
type Noop = contract.Noop

// Counter 是跨层共享的计数器。
type Counter struct {
	Requests atomic.Int64
	Fetches  atomic.Int64
	Failed   atomic.Int64
	Bytes    atomic.Int64
}

var _ contract.Metrics = (*Counter)(nil)

func (c *Counter) AddRequest()      { c.Requests.Add(1) }
func (c *Counter) AddFetch()        { c.Fetches.Add(1) }
func (c *Counter) AddFailed()       { c.Failed.Add(1) }
func (c *Counter) AddBytes(n int64) { c.Bytes.Add(n) }
