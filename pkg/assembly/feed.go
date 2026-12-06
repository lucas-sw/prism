package assembly

import (
	"sync"

	"github.com/lucas-sw/prism/pkg/interaction"
)

// frameFeed 是多播点：把每一帧原样递给全部订阅者，最后交还给默认日志 Hook。
// 订阅者在帧路径上同步执行，必须自行保证非阻塞。
type frameFeed struct {
	inner interaction.Hook

	mu   sync.RWMutex
	subs []interaction.Hook
}

func newFrameFeed(inner interaction.Hook) *frameFeed {
	return &frameFeed{inner: inner}
}

// OnFrame 实现 interaction.Hook：先分发给订阅者，再给默认日志 Hook。
func (f *frameFeed) OnFrame(e interaction.Event) {
	f.mu.RLock()
	subs := f.subs
	f.mu.RUnlock()
	for _, s := range subs {
		s.OnFrame(e)
	}
	if f.inner != nil {
		f.inner.OnFrame(e)
	}
}

func (f *frameFeed) add(h interaction.Hook) bool {
	if h == nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.subs {
		if s == h {
			return false
		}
	}
	f.subs = append(f.subs, h)
	return true
}

func (f *frameFeed) remove(h interaction.Hook) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, s := range f.subs {
		if s == h {
			f.subs = append(f.subs[:i], f.subs[i+1:]...)
			return true
		}
	}
	return false
}

// emitLeave 把「设备离线」作为一条带 Err 的合成帧交给订阅者。
// 观测端据此立刻下线设备卡片，框架本身不保存设备视图。
func (f *frameFeed) emitLeave(clientID string) {
	if clientID == "" {
		return
	}
	f.OnFrame(interaction.Event{
		Dir:      "leave",
		ClientID: clientID,
		Err:      ErrPeerLeft,
	})
}

// ErrPeerLeft 标记离线合成帧；只在 Dir == "leave" 的事件上出现。
var ErrPeerLeft = errPeerLeft{}

type errPeerLeft struct{}

func (errPeerLeft) Error() string { return "peer left" }
