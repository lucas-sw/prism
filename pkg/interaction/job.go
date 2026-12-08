package interaction

// 本文件提供可持久化的任务（Job）抽象。
//
// 场景：OTA 下载、批量上报这类「跨进程生命周期」的工作。进程重启或断线重连后，
// 业务不该从零开始，而应回到上次的游标继续。
//
// 分工：
//   - 框架只管「什么时候扫一次」和「把任务交给谁」；
//   - 存什么、怎么续、什么时候算完成，全由业务决定。

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"
)

// Job 是一条可持久化的工作项。
//
// State 是业务自己的进度快照（如 offset / version / 已确认分片），框架不解释。
type Job struct {
	// ID 全局唯一；同一业务重入用同一个 ID 覆盖，保证幂等。
	ID string
	// Kind 决定交给哪个 JobHandler 处理（如 "ota"）。
	Kind string
	// Owner 是任务归属的设备身份（服务端按 clientID 隔离）。
	Owner string
	// State 是业务进度快照，序列化格式由业务决定。
	State []byte
	// Updated 是最后一次更新时间。
	Updated time.Time
}

// JobStore 是任务的持久化后端。
//
// 可以由 pkg/db（SQLite）、pkg/cache（易失，仅重连用）或业务自己的文件实现。
type JobStore interface {
	// Load 返回全部未完成任务；重启后框架据此重放。
	Load(ctx context.Context) ([]Job, error)
	// Save 写入或覆盖一条任务（按 ID 幂等）。
	Save(ctx context.Context, j Job) error
	// Delete 删除一条任务；任务完成后必须删，否则每次启动都会重放。
	Delete(ctx context.Context, id string) error
}

// JobHandler 处理某一类任务。
type JobHandler interface {
	// Kind 与 Job.Kind 对应。
	Kind() string
	// Resume 尝试继续一条任务。
	//
	// 返回 nil 表示已圆满结束（框架会自动删除该任务）；
	// 返回 error 表示暂时无法推进（保留任务，等下一次扫描重试）；
	// 业务需要「任务真的还在」时保留任务即可。
	Resume(ctx context.Context, j Job) error
}

// JobRunner 把 JobStore 与 JobHandler 装配起来。
type JobRunner struct {
	store    JobStore
	handlers map[string]JobHandler
	mu       sync.Mutex
	resuming bool
}

// NewJobRunner 构造任务运行器。
func NewJobRunner(store JobStore, handlers ...JobHandler) (*JobRunner, error) {
	if store == nil {
		return nil, fmt.Errorf("[job] 需要 JobStore -> Hint: 用 pkg/db 或自建实现")
	}
	r := &JobRunner{store: store, handlers: map[string]JobHandler{}}
	for _, h := range handlers {
		if h == nil {
			continue
		}
		r.handlers[h.Kind()] = h
	}
	return r, nil
}

// ErrResumeInFlight 表示上一次扫描还没结束。
//
// 调用方应把它当成「本次跳过」而不是「没有任务」，最好记一条日志。
var ErrResumeInFlight = fmt.Errorf("[job] 上一次任务扫描尚未结束 -> Hint: 稍后重试，或等待其完成")

// TryResume 扫描一次持久化任务并逐条尝试激活。
//
// 调用时机由框架决定：进程启动后一次、登录/重连成功后一次。
// 返回已结束与仍在进行的条数，便于日志与验收。
//
// 并发安全：上一次还没扫完时返回 ErrResumeInFlight，不静默丢弃。
func (r *JobRunner) TryResume(ctx context.Context, owner string) (done, pending int, err error) {
	if r == nil {
		return 0, 0, nil
	}
	r.mu.Lock()
	if r.resuming {
		r.mu.Unlock()
		return 0, 0, ErrResumeInFlight
	}
	r.resuming = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.resuming = false
		r.mu.Unlock()
	}()

	jobs, lerr := r.store.Load(ctx)
	if lerr != nil {
		return 0, 0, fmt.Errorf("[job] 读取任务失败: %w", lerr)
	}
	// 固定顺序，保证重放可预期。
	sort.Slice(jobs, func(i, k int) bool { return jobs[i].ID < jobs[k].ID })

	for _, j := range jobs {
		if owner != "" && j.Owner != "" && j.Owner != owner {
			continue
		}
		h, ok := r.handlers[j.Kind]
		if !ok {
			// 没有对应的处理器：保留任务，等业务注册后再说。
			pending++
			continue
		}
		if rerr := h.Resume(ctx, j); rerr != nil {
			pending++
			continue
		}
		if derr := r.store.Delete(ctx, j.ID); derr != nil {
			return done, pending, fmt.Errorf("[job] 删除已完成任务 %s 失败: %w", j.ID, derr)
		}
		done++
	}
	return done, pending, nil
}

// MemoryJobStore 是进程内实现，仅用于测试与「断线重连」这类易失场景。
type MemoryJobStore struct {
	mu   sync.Mutex
	jobs map[string]Job
}

// NewMemoryJobStore 构造进程内任务存储。
func NewMemoryJobStore() *MemoryJobStore { return &MemoryJobStore{jobs: map[string]Job{}} }

// Load 实现 JobStore。
func (m *MemoryJobStore) Load(context.Context) ([]Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Job, 0, len(m.jobs))
	for _, j := range m.jobs {
		out = append(out, j)
	}
	return out, nil
}

// Save 实现 JobStore。
func (m *MemoryJobStore) Save(_ context.Context, j Job) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.jobs[j.ID] = j
	return nil
}

// Delete 实现 JobStore。
func (m *MemoryJobStore) Delete(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.jobs, id)
	return nil
}

// Save 写入一条任务（业务在推进进度时调用）。
func (r *JobRunner) Save(ctx context.Context, j Job) error {
	if r == nil {
		return fmt.Errorf("[job] 未配置 JobStore")
	}
	j.Updated = time.Now()
	return r.store.Save(ctx, j)
}

// Delete 删除一条任务（业务确认完成后调用）。
func (r *JobRunner) Delete(ctx context.Context, id string) error {
	if r == nil {
		return nil
	}
	return r.store.Delete(ctx, id)
}
