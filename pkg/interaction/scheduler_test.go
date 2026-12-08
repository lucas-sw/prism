package interaction_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lucas-sw/prism/pkg/interaction"
)

// fakeTask 是可编程的测试任务。
type fakeTask struct {
	name     string
	interval time.Duration
	fn       func(*interaction.Context) error
}

func (t *fakeTask) Name() string                     { return t.name }
func (t *fakeTask) Interval() time.Duration          { return t.interval }
func (t *fakeTask) Run(c *interaction.Context) error { return t.fn(c) }

type counterTask struct {
	name  string
	every time.Duration
	n     atomic.Int64
}

func (t *counterTask) Name() string            { return t.name }
func (t *counterTask) Interval() time.Duration { return t.every }
func (t *counterTask) Run(*interaction.Context) error {
	t.n.Add(1)
	return nil
}

// TestDynamicIntervalAndEnable 验证运行期调频与开关。
func TestDynamicIntervalAndEnable(t *testing.T) {
	task := &counterTask{name: "beat", every: time.Hour} // 自身间隔很长

	s := interaction.NewScheduler()
	if err := s.Add(task); err != nil {
		t.Fatal(err)
	}
	// 覆盖为 10ms，应快速触发
	if err := s.SetInterval("beat", 10*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := s.SetEnabled("beat", true); err != nil {
		t.Fatal(err)
	}
	s.Start()
	defer s.Stop()

	deadline := time.Now().Add(time.Second)
	for task.n.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if task.n.Load() < 2 {
		t.Fatalf("task ran %d times, want >=2", task.n.Load())
	}

	// 停用后不再增长
	if err := s.SetEnabled("beat", false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	base := task.n.Load()
	time.Sleep(100 * time.Millisecond)
	if task.n.Load() != base {
		t.Fatalf("disabled task kept running: %d -> %d", base, task.n.Load())
	}

	// 重新启用后恢复
	if err := s.SetEnabled("beat", true); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(time.Second)
	for task.n.Load() == base && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if task.n.Load() == base {
		t.Fatal("task did not resume after enable")
	}
}

func TestSchedulerUnknownTask(t *testing.T) {
	s := interaction.NewScheduler()
	if err := s.SetInterval("nope", time.Second); err != interaction.ErrNoTask {
		t.Fatalf("err = %v", err)
	}
	if err := s.SetEnabled("nope", true); err != interaction.ErrNoTask {
		t.Fatalf("err = %v", err)
	}
	if err := s.Add(&counterTask{name: "x", every: time.Second}); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(&counterTask{name: "x", every: time.Second}); err != interaction.ErrDuplicateTask {
		t.Fatalf("err = %v", err)
	}
}

func TestSchedulerResetRestartsTimer(t *testing.T) {
	s := interaction.NewScheduler()
	var n atomic.Int32
	task := &fakeTask{name: "r", interval: 80 * time.Millisecond, fn: func(*interaction.Context) error {
		n.Add(1)
		return nil
	}}
	if err := s.Add(task); err != nil {
		t.Fatal(err)
	}
	s.Start()
	defer s.Stop()

	time.Sleep(50 * time.Millisecond)
	// 触发前重置，应当把首轮推迟
	if err := s.Reset("r"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if got := n.Load(); got != 0 {
		t.Fatalf("reset 后 50ms 内不应触发，实际 %d 次", got)
	}
	time.Sleep(100 * time.Millisecond)
	if got := n.Load(); got == 0 {
		t.Fatal("reset 后应重新开始计时并触发")
	}
	if err := s.Reset("missing"); !errors.Is(err, interaction.ErrNoTask) {
		t.Fatalf("期望 interaction.ErrNoTask，实际 %v", err)
	}
}

func TestSchedulerTriggerRunsAndResets(t *testing.T) {
	s := interaction.NewScheduler()
	var n atomic.Int32
	task := &fakeTask{name: "g", interval: 10 * time.Second, fn: func(*interaction.Context) error {
		n.Add(1)
		return nil
	}}
	if err := s.Add(task); err != nil {
		t.Fatal(err)
	}
	s.Start()
	defer s.Stop()

	if err := s.Trigger("g"); err != nil {
		t.Fatal(err)
	}
	if got := n.Load(); got != 1 {
		t.Fatalf("trigger 应立即执行一次，实际 %d", got)
	}

	s.Pause()
	if err := s.Trigger("g"); !errors.Is(err, interaction.ErrTaskDisabled) {
		t.Fatalf("暂停时应返回 interaction.ErrTaskDisabled，实际 %v", err)
	}
	s.Resume()
	if err := s.SetEnabled("g", false); err != nil {
		t.Fatal(err)
	}
	if err := s.Trigger("g"); !errors.Is(err, interaction.ErrTaskDisabled) {
		t.Fatalf("停用时应返回 interaction.ErrTaskDisabled，实际 %v", err)
	}
}

func TestSchedulerPanicIsolated(t *testing.T) {
	s := interaction.NewScheduler()
	task := &fakeTask{name: "p", interval: 20 * time.Millisecond, fn: func(*interaction.Context) error {
		panic("boom")
	}}
	if err := s.Add(task); err != nil {
		t.Fatal(err)
	}
	s.Start()
	time.Sleep(60 * time.Millisecond)
	s.Stop() // 不应 panic 或死锁
}

func TestSchedulerConcurrentOps(t *testing.T) {
	s := interaction.NewScheduler()
	task := &fakeTask{name: "c", interval: 20 * time.Millisecond, fn: func(*interaction.Context) error { return nil }}
	if err := s.Add(task); err != nil {
		t.Fatal(err)
	}
	s.Start()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				switch (i + j) % 6 {
				case 0:
					_ = s.Reset("c")
				case 1:
					_ = s.Trigger("c")
				case 2:
					_ = s.SetInterval("c", time.Duration(10+j)*time.Millisecond)
				case 3:
					_ = s.SetEnabled("c", j%2 == 0)
				case 4:
					s.Pause()
				case 5:
					s.Resume()
				}
			}
		}(i)
	}
	wg.Wait()
	s.Stop()
}

// 运行中注册的任务必须立即生效，不能等到重启。
func TestSchedulerAddAfterStartRuns(t *testing.T) {
	s := interaction.NewScheduler()
	first := &fakeTask{name: "a", interval: time.Hour, fn: func(*interaction.Context) error { return nil }}
	if err := s.Add(first); err != nil {
		t.Fatal(err)
	}
	s.Start()
	defer s.Stop()

	var n atomic.Int32
	late := &fakeTask{name: "late", interval: 30 * time.Millisecond, fn: func(*interaction.Context) error {
		n.Add(1)
		return nil
	}}
	if err := s.Add(late); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) && n.Load() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if n.Load() == 0 {
		t.Fatal("运行中新增的任务未被调度")
	}
}

// TestSchedulerStopCancelsRunningTask：任务阻塞在 c.Ctx().Done() 时，Stop 必须快速返回。
func TestSchedulerStopCancelsRunningTask(t *testing.T) {
	started := make(chan struct{})
	task := &fakeTask{
		name:     "block",
		interval: 10 * time.Millisecond,
		fn: func(c *interaction.Context) error {
			select {
			case started <- struct{}{}:
			default:
			}
			<-c.Ctx().Done()
			return nil
		},
	}
	s := interaction.NewScheduler()
	if err := s.Add(task); err != nil {
		t.Fatal(err)
	}
	s.Start()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("task 未启动")
	}

	done := make(chan struct{})
	go func() { s.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Stop 被阻塞任务卡住")
	}
}

// TestSchedulerConcurrentStartStop：并发 Start/Stop 不 panic、不残留协程状态。
func TestSchedulerConcurrentStartStop(t *testing.T) {
	task := &counterTask{name: "flap", every: 5 * time.Millisecond}
	s := interaction.NewScheduler()
	if err := s.Add(task); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 30; j++ {
				s.Start()
				time.Sleep(time.Millisecond)
				s.Stop()
			}
		}()
	}
	wg.Wait()
	s.Stop() // 幂等
}

// TestSchedulerRestartAfterStop：Stop 后可以重新 Start 并继续触发。
func TestSchedulerRestartAfterStop(t *testing.T) {
	task := &counterTask{name: "again", every: 5 * time.Millisecond}
	s := interaction.NewScheduler()
	if err := s.Add(task); err != nil {
		t.Fatal(err)
	}

	s.Start()
	time.Sleep(30 * time.Millisecond)
	s.Stop()
	before := task.n.Load()

	s.Start()
	deadline := time.Now().Add(time.Second)
	for task.n.Load() <= before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	s.Stop()
	if task.n.Load() <= before {
		t.Fatal("重启后任务未继续触发")
	}
}
