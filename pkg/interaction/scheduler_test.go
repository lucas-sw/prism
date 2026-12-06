package interaction_test

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/lucas-sw/prism/pkg/interaction"
)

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
