package launcher

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

// recorder 记录服务启动顺序；Run 阻塞到 ctx 取消，模拟真实服务。
type recorder struct {
	mu    sync.Mutex
	order []string
}

func (r *recorder) add(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.order = append(r.order, name)
}

func (r *recorder) got() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.order...)
}

// stubRun 是只需占位、不真正启动的 Run。
func stubRun(context.Context, *slog.Logger) error { return nil }

func names(specs []Spec) string {
	out := make([]string, len(specs))
	for i, s := range specs {
		out[i] = s.Name
	}
	return strings.Join(out, ",")
}

// runFor 跑 app.Run 一小段时间后取消。
func runFor(t *testing.T, opts ...Option) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, slog.Default(), opts...) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run 未在 ctx 取消后退出")
	}
}

func blocking(name string, rec *recorder) func(ctx context.Context, logger *slog.Logger) error {
	return func(ctx context.Context, _ *slog.Logger) error {
		rec.add(name)
		<-ctx.Done()
		return nil
	}
}

func TestSortedDefaultsServerBeforeClient(t *testing.T) {
	Reset()
	t.Cleanup(Reset)
	// 故意先注册 client，验证默认顺序不看注册顺序。
	Register(Spec{Name: "demo_client", Role: "client", Run: stubRun})
	Register(Spec{Name: "zz_server", Role: "server", Run: stubRun})

	if got, want := names(sorted(registry)), "zz_server,demo_client"; got != want {
		t.Fatalf("默认排序 = %s，期望 %s", got, want)
	}
}

func TestSortedExplicitOrderWins(t *testing.T) {
	Reset()
	t.Cleanup(Reset)
	Register(Spec{Name: "demo_client", Role: "client", Order: 1, Run: stubRun})
	Register(Spec{Name: "demo_server", Role: "server", Order: 2, Run: stubRun})

	if got, want := names(sorted(registry)), "demo_client,demo_server"; got != want {
		t.Fatalf("显式 order 排序 = %s，期望 %s", got, want)
	}
}

// TestServerReadyGatesClient 验证真实语义：server 的 Ready 关闭前不拉起 client。
func TestServerReadyGatesClient(t *testing.T) {
	Reset()
	t.Cleanup(Reset)
	rec := &recorder{}
	ready := make(chan struct{})

	Register(Spec{
		Name: "demo_client", Role: "client",
		Run: blocking("demo_client", rec),
	})
	Register(Spec{
		Name: "demo_server", Role: "server",
		Run: func(ctx context.Context, _ *slog.Logger) error {
			rec.add("demo_server")
			time.Sleep(20 * time.Millisecond) // 模拟 listen 耗时
			close(ready)
			<-ctx.Done()
			return nil
		},
		Ready: ready,
	})

	runFor(t)
	if got := rec.got(); len(got) < 2 || got[0] != "demo_server" || got[1] != "demo_client" {
		t.Fatalf("启动顺序 = %v，期望 server 先于 client", got)
	}
}

func TestOnlySelectsSubset(t *testing.T) {
	Reset()
	t.Cleanup(Reset)
	rec := &recorder{}
	ready := make(chan struct{})
	close(ready)

	Register(Spec{Name: "demo_server", Role: "server", Run: blocking("demo_server", rec), Ready: ready})
	Register(Spec{Name: "demo_client", Role: "client", Run: blocking("demo_client", rec)})

	runFor(t, Only("demo_client"))
	if got := rec.got(); len(got) != 1 || got[0] != "demo_client" {
		t.Fatalf("Only 未生效：%v", got)
	}
}

func TestOnlyUnknownService(t *testing.T) {
	Reset()
	t.Cleanup(Reset)
	Register(Spec{Name: "demo_server", Role: "server", Run: stubRun})

	if err := Run(context.Background(), slog.Default(), Only("nope")); err == nil {
		t.Fatal("未知服务应当报错")
	}
}

func TestDuplicateRegisterPanics(t *testing.T) {
	Reset()
	t.Cleanup(Reset)
	Register(Spec{Name: "demo_server", Role: "server", Run: stubRun})
	defer func() {
		if recover() == nil {
			t.Fatal("重复注册应当 panic")
		}
	}()
	Register(Spec{Name: "demo_server", Role: "server", Run: stubRun})
}

func TestFailFastOffKeepsRunning(t *testing.T) {
	Reset()
	t.Cleanup(Reset)

	stop := make(chan struct{})
	Register(Spec{
		Name: "bad", Role: "server",
		Run: func(context.Context, *slog.Logger) error { return errors.New("boom") },
	})
	Register(Spec{
		Name: "good", Role: "client",
		Run: func(ctx context.Context, _ *slog.Logger) error {
			<-stop
			return nil
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, slog.Default(), FailFast(false)) }()

	time.Sleep(50 * time.Millisecond) // 让 bad 失败、good 起来
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("FailFast(false) 不应返回错误：%v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run 未退出")
	}
	close(stop)
}

func TestServicesFromArgs(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"-services=a,b"}, "a,b"},
		{[]string{"--services=c"}, "c"},
		{[]string{"-services", "d,e"}, "d,e"},
		{[]string{"-test.v"}, ""},
	}
	for _, c := range cases {
		got := ServicesFromArgs(c.args)
		if want := strings.Join(strings.Split(c.want, ","), ","); want == "" {
			if len(got) != 0 {
				t.Fatalf("args %v: 期望空，得到 %v", c.args, got)
			}
			continue
		}
		if strings.Join(got, ",") != c.want {
			t.Fatalf("args %v: 得到 %v，期望 %s", c.args, got, c.want)
		}
	}
}
