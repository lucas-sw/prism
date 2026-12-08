package interaction

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// ErrDuplicateTask 表示同名任务重复注册。
var ErrDuplicateTask = errors.New("prism/interaction: duplicate task name")

// ErrNoTask 表示任务不存在。
var ErrNoTask = errors.New("prism/interaction: task not found")

// ErrTaskDisabled 表示任务已被停用或调度器处于暂停态。
var ErrTaskDisabled = errors.New("prism/interaction: task disabled")

// Task 是周期任务。Interval 每轮重新询问，因此天然支持动态间隔。
type Task interface {
	Name() string
	Interval() time.Duration
	Run(c *Context) error
}

type entry struct {
	task     Task
	interval time.Duration
	override bool
	enabled  bool
	reset    chan struct{} // 非阻塞信号：丢弃当前计时重新开始
	// loginAt 是最近一次 Resume（登录成功）的时刻；login_after 以此为准。
	loginAt time.Time
	// fired 记录任务是否已成功发送过一轮（配合「只发一次」）。
	fired bool
}

// Scheduler 是动态定时任务管理器。
//
// 支持运行期 SetInterval / SetEnabled，且每轮重新读取间隔。
//
// 一轮 Start..Stop 对应一个 runState：独立的 ctx（任务可感知取消）与 WaitGroup
// （避免 Stop 的 Wait 与下一次 Start 的 Add 撞车）。
type Scheduler struct {
	mu      sync.Mutex
	entries map[string]*entry
	order   []string
	run     *runState // nil 表示未运行
	paused  bool
}

// runState 是一轮运行的状态；Stop 后整轮丢弃，重启时新建。
type runState struct {
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewScheduler 创建调度器。
func NewScheduler() *Scheduler {
	return &Scheduler{entries: make(map[string]*entry)}
}

// Add 注册任务，默认启用且无覆盖间隔。
func (s *Scheduler) Add(t Task) error {
	if t == nil || t.Name() == "" {
		return errors.New("prism/interaction: invalid task")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, dup := s.entries[t.Name()]; dup {
		return ErrDuplicateTask
	}
	e := &entry{task: t, enabled: true, reset: make(chan struct{}, 1)}
	s.entries[t.Name()] = e
	s.order = append(s.order, t.Name())
	// 已在运行的调度器要为新任务补起协程，否则后注册的任务永远不会触发。
	if s.run != nil {
		s.run.wg.Add(1)
		go s.loop(s.run, t.Name())
	}
	return nil
}

// SetInterval 覆盖任务间隔；d<=0 表示恢复任务自身 Interval()。
func (s *Scheduler) SetInterval(name string, d time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[name]
	if !ok {
		return ErrNoTask
	}
	if d <= 0 {
		e.override = false
		return nil
	}
	e.interval = d
	e.override = true
	return nil
}

// SetEnabled 启用/停用任务。
func (s *Scheduler) SetEnabled(name string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[name]
	if !ok {
		return ErrNoTask
	}
	e.enabled = enabled
	return nil
}

// Reset 重置指定任务的下一轮计时（从当前时刻重新起算）。
// 常用于业务单独推送后，避免紧接着又触发一次周期推送。
func (s *Scheduler) Reset(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[name]
	if !ok {
		return ErrNoTask
	}
	select {
	case e.reset <- struct{}{}:
	default: // 已有待处理的重置信号，合并
	}
	return nil
}

// Trigger 立即触发一轮执行，并重置计时。
// 全局暂停或任务停用时返回 ErrTaskDisabled，不做任何动作。
func (s *Scheduler) Trigger(name string) error {
	s.mu.Lock()
	e, ok := s.entries[name]
	if !ok {
		s.mu.Unlock()
		return ErrNoTask
	}
	enabled := e.enabled && !s.paused
	task := e.task
	reset := e.reset
	s.mu.Unlock()

	if !enabled {
		return ErrTaskDisabled
	}
	select {
	case reset <- struct{}{}:
	default:
	}
	ctx := context.Background()
	if run := s.state(); run != nil {
		ctx = run.ctx
	}
	c := NewContext(ctx, nil, "", 0, 0, nil)
	return s.runTask(task, c)
}

// state 返回当前运行状态（未运行时为 nil）。
func (s *Scheduler) state() *runState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.run
}

// runTask 执行一轮任务，把 panic 隔离在调度协程之外。
func (s *Scheduler) runTask(t Task, c *Context) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("prism/interaction: task %s panic: %v", t.Name(), rec)
		}
	}()
	return t.Run(c)
}

// Pause 暂停全部任务执行（保留协程与计时）。
func (s *Scheduler) Pause() {
	s.mu.Lock()
	s.paused = true
	s.mu.Unlock()
}

// Resume 恢复执行。
// Resume 恢复全部任务执行，并以当前时刻作为「登录成功」的基准。
//
// login_after 的延迟从这一刻算起：登录成功才 Resume，所以
// login_after = "5s" 就是「登录成功后 5 秒发第一包」。
func (s *Scheduler) Resume() {
	now := time.Now()
	s.mu.Lock()
	s.paused = false
	for _, e := range s.entries {
		e.loginAt = now
		// 只有声明了 login_after 的任务才需要「重新等待」：
		// 纯周期任务的重登不应该打乱它的相位。
		if loginDelayOf(e.task) > 0 {
			e.fired = false
			// 打断在途计时，让本轮重新按登录时刻评估，
			// 否则重登后要等完上一个 interval 才响应。
			select {
			case e.reset <- struct{}{}:
			default:
			}
		}
	}
	s.mu.Unlock()
}

// Paused 返回当前是否暂停。
func (s *Scheduler) Paused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.paused
}

// Start 为每个任务起协程。
func (s *Scheduler) Start() {
	s.mu.Lock()
	if s.run != nil {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &runState{ctx: ctx, cancel: cancel}
	names := append([]string(nil), s.order...)
	// 在锁内完成 Add：否则 Stop 的 Wait 可能先返回，Add 落在一轮已结束的 wg 上。
	run.wg.Add(len(names))
	s.run = run
	s.mu.Unlock()

	for _, n := range names {
		go s.loop(run, n)
	}
}

func (s *Scheduler) loop(run *runState, name string) {
	defer run.wg.Done()
	for {
		s.mu.Lock()
		e := s.entries[name]
		if e == nil {
			s.mu.Unlock()
			return
		}
		every := e.task.Interval()
		if e.override {
			every = e.interval
		}
		enabled := e.enabled && !s.paused
		loginAt := e.loginAt
		fired := e.fired
		s.mu.Unlock()

		// 只发一次的任务发过就退出。
		if fired && every <= 0 {
			return
		}

		// 等待窗口：未登录 / login_after 未到 → 短轮询；
		// 到点后立刻发（不再等一个 interval），保证「登录后 N 秒」精确。
		wait := loginDelayOf(e.task)
		blocked := false
		var d time.Duration
		switch {
		case wait > 0 && !fired:
			if loginAt.IsZero() {
				blocked, d = true, 100*time.Millisecond
			} else if rem := wait - time.Since(loginAt); rem > 0 {
				blocked, d = true, min(rem, 100*time.Millisecond)
			} else {
				d = 0 // 到点：立即发送
			}
		case every <= 0:
			d = 100 * time.Millisecond // 一次性任务：轮询到能发
		case !enabled && every > 200*time.Millisecond:
			d = 200 * time.Millisecond // 停用任务短轮询，便于快速恢复
		default:
			d = every
		}

		timer := time.NewTimer(d)
		s.mu.Lock()
		sig := e.reset
		s.mu.Unlock()
		select {
		case <-run.ctx.Done():
			timer.Stop()
			return
		case <-sig:
			timer.Stop()
			continue // 计时被重置：丢弃本轮
		case <-timer.C:
			if !enabled {
				continue
			}
			// 到点后用最新状态重新判定：本轮等待期间可能发生了重新登录。
			s.mu.Lock()
			loginAt = e.loginAt
			fired = e.fired
			s.mu.Unlock()
			if wait2 := loginDelayOf(e.task); wait2 > 0 && !fired {
				if loginAt.IsZero() || time.Since(loginAt) < wait2 {
					continue
				}
			}
			if blocked {
				continue
			}
			c := NewContext(run.ctx, nil, "", 0, 0, nil)
			_ = s.runTask(e.task, c)
			s.mu.Lock()
			if e2 := s.entries[name]; e2 != nil {
				e2.fired = true
			}
			s.mu.Unlock()
		}
	}
}

// loginDelayOf 返回任务的登录后延迟；不支持该能力时返回 0。
func loginDelayOf(t Task) time.Duration {
	if v, ok := t.(interface{ LoginDelay() time.Duration }); ok {
		return v.LoginDelay()
	}
	return 0
}

// Stop 停止全部任务并等待退出。
//
// 先摘掉本轮 runState（并发 Start 会拿到全新的 ctx 与 wg），再 cancel 并等待：
// 正在执行的任务通过 c.Ctx() 感知取消，不会把 Stop 永远卡住。
func (s *Scheduler) Stop() {
	s.mu.Lock()
	run := s.run
	if run == nil {
		s.mu.Unlock()
		return
	}
	s.run = nil
	s.mu.Unlock()

	run.cancel()
	run.wg.Wait()
}
