package interaction_test

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lucas-sw/prism/pkg/interaction"
)

// loginTask 只实现调度器需要的接口，避免引入 protobuf。
type loginTask struct {
	name       string
	every      time.Duration
	loginAfter time.Duration
	n          int64
	mu         sync.Mutex
	at         []time.Time
}

func (f *loginTask) Name() string              { return f.name }
func (f *loginTask) Interval() time.Duration   { return f.every }
func (f *loginTask) LoginDelay() time.Duration { return f.loginAfter }
func (f *loginTask) Run(*interaction.Context) error {
	atomic.AddInt64(&f.n, 1)
	f.mu.Lock()
	f.at = append(f.at, time.Now())
	f.mu.Unlock()
	return nil
}

// since 返回 after 之后第一次发送距 after 的间隔；没有则 ok=false。
func (f *loginTask) firstAfter(after time.Time) (time.Duration, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ts := range f.at {
		if ts.After(after) {
			return ts.Sub(after), true
		}
	}
	return 0, false
}
func (f *loginTask) got() int64 { return atomic.LoadInt64(&f.n) }

// TestLoginAfterDelaysFirstFire 验证 login_after 语义：
//
//	未登录：不发；登录后未到 login_after：不发；到点后按 interval 发。
func TestLoginAfterDelaysFirstFire(t *testing.T) {
	s := interaction.NewScheduler()
	task := &loginTask{name: "hb", every: 50 * time.Millisecond, loginAfter: 300 * time.Millisecond}
	if err := s.Add(task); err != nil {
		t.Fatal(err)
	}
	s.Start()
	defer s.Stop()

	// 未登录：即使过了 interval 也不能发。
	time.Sleep(200 * time.Millisecond)
	if got := task.got(); got != 0 {
		t.Fatalf("未登录不应发送，实际 %d 次", got)
	}

	// 登录（Resume）后、login_after 未到：仍不发。
	s.Resume()
	time.Sleep(150 * time.Millisecond)
	if got := task.got(); got != 0 {
		t.Fatalf("login_after 未到不应发送，实际 %d 次", got)
	}

	// 到点后开始按 interval 发。
	time.Sleep(300 * time.Millisecond)
	if got := task.got(); got < 2 {
		t.Fatalf("login_after 到点后应按 interval 连续发送，实际 %d 次", got)
	}
}

// TestOneShotTaskStopsAfterFirstFire 验证 interval 为空的任务只发一次。
func TestOneShotTaskStopsAfterFirstFire(t *testing.T) {
	s := interaction.NewScheduler()
	task := &loginTask{name: "once", every: 0, loginAfter: 0}
	if err := s.Add(task); err != nil {
		t.Fatal(err)
	}
	s.Start()
	defer s.Stop()
	s.Resume()

	time.Sleep(300 * time.Millisecond)
	if got := task.got(); got != 1 {
		t.Fatalf("一次性任务应只发 1 次，实际 %d 次", got)
	}
}

// TestReLoginWaitsAgain 验证「重新登录也是登录」：
//
//	每次 Resume（登录/重连）后，login_after 都要重新等待。
func TestReLoginWaitsAgain(t *testing.T) {
	s := interaction.NewScheduler()
	task := &loginTask{name: "hb", every: 50 * time.Millisecond, loginAfter: 200 * time.Millisecond}
	if err := s.Add(task); err != nil {
		t.Fatal(err)
	}
	s.Start()
	defer s.Stop()

	s.Resume()
	time.Sleep(350 * time.Millisecond)

	// 重新登录：之后第一包必须等满 login_after。
	relogin := time.Now()
	s.Resume()
	time.Sleep(400 * time.Millisecond)

	gap, ok := task.firstAfter(relogin)
	if !ok {
		t.Fatal("重新登录后应恢复发送")
	}
	if gap < 180*time.Millisecond {
		t.Fatalf("重新登录后第一包应等满 login_after(200ms)，实际 %v", gap)
	}
}
