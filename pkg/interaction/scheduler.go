package interaction

import (
	"context"
	"errors"
	"sync"
	"time"
)

// ErrDuplicateTask 表示同名任务重复注册。
var ErrDuplicateTask = errors.New("prism/interaction: duplicate task name")

// ErrNoTask 表示任务不存在。
var ErrNoTask = errors.New("prism/interaction: task not found")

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
}

// Scheduler 是动态定时任务管理器。
//
// 支持运行期 SetInterval / SetEnabled，且每轮重新读取间隔。
type Scheduler struct {
	mu      sync.Mutex
	entries map[string]*entry
	order   []string
	running bool
	paused  bool
	stop    chan struct{}
	wg      sync.WaitGroup
}

// NewScheduler 创建调度器。
func NewScheduler() *Scheduler {
	return &Scheduler{entries: make(map[string]*entry), stop: make(chan struct{})}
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
	s.entries[t.Name()] = &entry{task: t, enabled: true}
	s.order = append(s.order, t.Name())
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

// Pause 暂停全部任务执行（保留协程与计时）。
func (s *Scheduler) Pause() {
	s.mu.Lock()
	s.paused = true
	s.mu.Unlock()
}

// Resume 恢复执行。
func (s *Scheduler) Resume() {
	s.mu.Lock()
	s.paused = false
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
	if s.running {
		s.mu.Unlock()
		return
	}
	s.running = true
	names := append([]string(nil), s.order...)
	stop := s.stop // 捕获本轮通道，避免与 Stop 竞争
	s.mu.Unlock()

	for _, n := range names {
		s.wg.Add(1)
		go s.loop(n, stop)
	}
}

func (s *Scheduler) loop(name string, stop <-chan struct{}) {
	defer s.wg.Done()
	for {
		s.mu.Lock()
		e := s.entries[name]
		d := e.task.Interval()
		if e.override {
			d = e.interval
		}
		enabled := e.enabled && !s.paused
		s.mu.Unlock()

		if d <= 0 {
			d = time.Second
		}
		// 停用任务用短周期轮询，便于快速恢复
		if !enabled && d > 200*time.Millisecond {
			d = 200 * time.Millisecond
		}

		timer := time.NewTimer(d)
		select {
		case <-stop:
			timer.Stop()
			return
		case <-timer.C:
			if !enabled {
				continue
			}
			c := NewContext(context.Background(), nil, "", 0, 0, nil)
			_ = e.task.Run(c) // 错误只记日志，不中断循环
		}
	}
}

// Stop 停止全部任务并等待退出。
func (s *Scheduler) Stop() {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	s.running = false
	close(s.stop)
	s.stop = make(chan struct{})
	s.mu.Unlock()
	s.wg.Wait()
}
