// Package bus 是 L2 编排：保证同一 key 只有一个 Entry 与一个 Worker。
package bus

import (
	"context"
	"sync"
	"time"

	"github.com/lucas-sw/prism/pkg/httpproxy/contract"
	"github.com/lucas-sw/prism/pkg/httpproxy/internal/entry"
	"github.com/lucas-sw/prism/pkg/httpproxy/internal/worker"
)

// Cooldown 是失败后的冷却时间（不暴露配置）。
const Cooldown = 30 * time.Second

// Manager 维护 key → Entry，并按需启动 Worker。
type Manager struct {
	St  contract.Store
	F   contract.Fetcher
	Obs contract.Observer
	Ctr contract.Metrics
	Ctx context.Context

	mu      sync.Mutex
	entries map[string]*entry.Entry
	running map[string]bool
}

// New 创建编排器。
func New(ctx context.Context, st contract.Store, f contract.Fetcher, obs contract.Observer, ctr contract.Metrics) *Manager {
	return &Manager{
		St: st, F: f, Obs: obs, Ctr: ctr, Ctx: ctx,
		entries: make(map[string]*entry.Entry), running: make(map[string]bool),
	}
}

// Get 返回 key 的 Entry；必要时启动 Worker。
//
// 第二个返回值为 true 表示处于失败冷却期，调用方应回 503。
func (m *Manager) Get(key string) (contract.EntryReader, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	e := m.entries[key]
	if e == nil {
		e = entry.New(key)
		m.entries[key] = e
	}

	snap := e.Snapshot()
	if snap.State == entry.StateFailed {
		if time.Since(snap.Since) < Cooldown {
			return e, true
		}
		e.Revive()
		if m.Obs != nil {
			m.Obs.State(contract.StateEvent{Key: key, From: snap.State.String(), To: e.Snapshot().State.String()})
		}
	}

	if !m.running[key] {
		m.running[key] = true
		w := &worker.Worker{Key: key, Entry: e, Store: m.St, Fetch: m.F, Obs: m.Obs, Ctr: m.Ctr}
		go func() {
			defer func() {
				m.mu.Lock()
				delete(m.running, key)
				m.mu.Unlock()
			}()
			w.Run(m.Ctx)
		}()
	}
	return e, false
}
