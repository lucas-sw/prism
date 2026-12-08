package assembly

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lucas-sw/prism/pkg/interaction"
	pnet "github.com/lucas-sw/prism/pkg/net"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// recHook 记录收到的帧事件。
type recHook struct {
	mu   sync.Mutex
	evts []interaction.Event
}

func (h *recHook) OnFrame(e interaction.Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.evts = append(h.evts, e)
}

func (h *recHook) all() []interaction.Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]interaction.Event, len(h.evts))
	copy(out, h.evts)
	return out
}

func TestSubscribeFanout(t *testing.T) {
	cfg := serverCfg()
	rt, err := Build(cfg, Blueprint{Protocol: newStub(0x80, 0x00), Transport: pnet.NewInProcessTransport()})
	if err != nil {
		t.Fatal(err)
	}
	a, b := &recHook{}, &recHook{}
	cancelA := rt.Subscribe(a)
	cancelB := rt.Subscribe(b)
	defer cancelB()

	ev := interaction.Event{Dir: "in", Cmd: 0x10, ClientID: "C1"}
	rt.Hook().OnFrame(ev)
	if len(a.all()) != 1 || len(b.all()) != 1 {
		t.Fatalf("expect both subscribers got 1 event, got %d / %d", len(a.all()), len(b.all()))
	}

	cancelA()
	cancelA() // 幂等：重复取消不 panic
	rt.Hook().OnFrame(ev)
	if len(a.all()) != 1 {
		t.Fatal("unsubscribed hook must not receive more events")
	}
	if len(b.all()) != 2 {
		t.Fatal("remaining subscriber must keep receiving")
	}
}

func TestSubscribeWithBusinessHook(t *testing.T) {
	// 业务 Hook（Blueprint.Hook）与运行时订阅者同时挂在帧路径上。
	inner := &recHook{}
	cfg := serverCfg()
	rt, err := Build(cfg, Blueprint{Protocol: newStub(0x80, 0x00), Transport: pnet.NewInProcessTransport(), Hook: inner})
	if err != nil {
		t.Fatal(err)
	}
	sub := &recHook{}
	cancel := rt.Subscribe(sub)
	defer cancel()
	feed := rt.Hook().(*frameFeed)
	feed.OnFrame(interaction.Event{Dir: "out", Cmd: 0x01})
	if len(inner.all()) != 1 || len(sub.all()) != 1 {
		t.Fatalf("both hooks must see the frame: %d / %d", len(inner.all()), len(sub.all()))
	}
	if feed.inner == nil {
		t.Fatal("default log hook must stay at the tail")
	}
}

func TestLeaveEvent(t *testing.T) {
	cfg := serverCfg()
	rt, err := Build(cfg, Blueprint{Protocol: newStub(0x80, 0x00), Transport: pnet.NewInProcessTransport()})
	if err != nil {
		t.Fatal(err)
	}
	h := &recHook{}
	cancel := rt.Subscribe(h)
	defer cancel()
	rt.feed.emitLeave("C1")
	evs := h.all()
	if len(evs) != 1 || evs[0].Dir != "leave" || evs[0].ClientID != "C1" {
		t.Fatalf("leave event = %+v", evs)
	}
	if !errors.Is(evs[0].Err, ErrPeerLeft) {
		t.Fatalf("leave err = %v", evs[0].Err)
	}
}

func TestRunInfoExposesDeclaration(t *testing.T) {
	cfg := serverCfg()
	rt, err := Build(cfg, Blueprint{Protocol: newStub(0x80, 0x00), Transport: pnet.NewInProcessTransport()})
	if err != nil {
		t.Fatal(err)
	}
	info := rt.Run()
	if info.App == "" || info.Role != "server" || info.Logger == nil {
		t.Fatalf("run info = %+v", info)
	}
	if info.Meta == nil || info.Groups == nil || info.Oneway == nil || info.Periodic == nil {
		t.Fatalf("run info maps must be non-nil: %+v", info)
	}
}

func TestObserveDisabled(t *testing.T) {
	cfg := serverCfg()
	rt, err := Build(cfg, Blueprint{Protocol: newStub(0x80, 0x00), Transport: pnet.NewInProcessTransport()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.ToObserve(); err == nil {
		t.Fatal("observe must be disabled without [ui]")
	}
}

func TestObserveEndpoint(t *testing.T) {
	cfg := serverCfg()
	cfg.UI = UIConfig{Enabled: true, Addr: "127.0.0.1:0"}
	if !cfg.UI.Enabled {
		t.Fatal("[ui] addr implies enabled")
	}
	rt, err := Build(cfg, Blueprint{Protocol: newStub(0x80, 0x00), Transport: pnet.NewInProcessTransport()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rt.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	ob, err := rt.ToObserve()
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string, v any) {
		t.Helper()
		resp, err := http.Get("http://" + ob.Addr + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}

	var st ObserveStatus
	get("/api/state", &st)
	if st.Role != "server" || st.App != cfg.Service.Name {
		t.Fatalf("state = %+v", st)
	}

	// 观测端点必须消费同一份事件流，否则跨进程面板看不到帧
	rt.Hook().OnFrame(interaction.Event{Dir: "in", Cmd: 0x10, Msg: "BootNotificationReq", ClientID: "CP-1"})
	var frames []ObservedFrame
	get("/api/events", &frames)
	if len(frames) != 1 || frames[0].Cmd != 0x10 || frames[0].ClientID != "CP-1" {
		t.Fatalf("events = %+v", frames)
	}

	// 声明用于外部面板配对
	var metas []ObserveMeta
	get("/api/meta", &metas)
	if len(metas) != 0 {
		t.Fatalf("stub protocol has no Meta(), got %+v", metas)
	}

	// 核心不提供任何前端
	for _, p := range []string{"/", "/static/app.js", "/index.html"} {
		resp, err := http.Get("http://" + ob.Addr + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("core must not serve panel %s, got %d", p, resp.StatusCode)
		}
	}
}

func TestInboundFramesReachSubscribers(t *testing.T) {
	cfg := serverCfg()
	tr := pnet.NewInProcessTransport()
	bpSrv := Blueprint{
		Protocol:  newStub(0x80, 0x00, 0x01),
		Transport: tr,
		LoginCmd:  0x00,
		LoginKey:  func(m proto.Message) string { return m.(*wrapperspb.StringValue).Value },
		Handlers: map[uint32]interaction.Handler{
			0x00: stubHandlers()[0x00],
			// 单向：不回包，避免依赖 stub 的应答配对
			0x01: func(c *interaction.Context) error { return nil },
		},
	}
	srv, err := Build(cfg, bpSrv)
	if err != nil {
		t.Fatal(err)
	}
	got := &recHook{}
	cancel := srv.Subscribe(got)
	defer cancel()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Shutdown(context.Background()) }()

	cli, err := Build(clientCfg(), Blueprint{
		Protocol:  newStub(0x80, 0x00, 0x01),
		Transport: tr,
		Handlers:  stubHandlers(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cli.Shutdown(context.Background()) }()

	if err := cli.Egress().Send(ctx, cli.Peers()[0], 0x01, wrapperspb.String("hi")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, e := range got.all() {
			if e.Dir == "in" && e.Cmd == 0x01 {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("subscriber saw no inbound frame of 0x01: %+v", got.all())
}

var errBoom = errors.New("boom")

func TestSlogHookFrame(t *testing.T) {
	var buf bytes.Buffer
	h := &slogHook{log: slog.New(slog.NewJSONHandler(&buf, nil))}
	h.OnFrame(interaction.Event{Dir: "in", Cmd: 0x07, Msg: "apps", ClientID: "D1", Dur: time.Millisecond})
	h.OnFrame(interaction.Event{Dir: "in", Cmd: 0x07, Msg: "apps", ClientID: "D1", Err: errBoom})
	out := buf.String()
	if !strings.Contains(out, `"msg":"frame"`) || !strings.Contains(out, `"outcome":"sys_err"`) {
		t.Fatalf("hook output = %q", out)
	}
	if !strings.Contains(out, `"level":"INFO"`) {
		t.Fatalf("应为标准 slog JSON: %q", out)
	}
}

func TestSlogHookPulse(t *testing.T) {
	var buf bytes.Buffer
	h := &slogHook{
		log:      slog.New(slog.NewJSONHandler(&buf, nil)),
		periodic: map[uint32]time.Duration{0x03: 5 * time.Second},
		oneway:   map[uint32]bool{},
	}
	h.OnFrame(interaction.Event{Cmd: 0x03, Dir: "in", ClientID: "D1"})
	h.OnFrame(interaction.Event{Cmd: 0x03, Dir: "in", ClientID: "D1"})
	h.OnFrame(interaction.Event{Cmd: 0x03, Dir: "in", ClientID: "D1"})
	out := buf.String()
	for _, want := range []string{`"msg":"♥ pulse"`, `"beat":`, `"bpm":`, `"interval_ms":`} {
		if !strings.Contains(out, want) {
			t.Fatalf("pulse output 缺少 %q: %q", want, out)
		}
	}
	// 数值字段应是数字而不是字符串，便于采集端聚合
	if strings.Contains(out, `"bpm":"`) {
		t.Fatalf("bpm 应为数字: %q", out)
	}
}

func TestStddev(t *testing.T) {
	if stddev(nil) != 0 || stddev([]float64{1}) != 0 {
		t.Fatal("small slices should be 0")
	}
	if got := stddev([]float64{2, 4}); got != 1 {
		t.Fatalf("stddev = %v", got)
	}
}

// oddHook 含 map/func 字段：接口值不可比较，订阅/取消不得依赖 == 比较。
type oddHook struct {
	m map[string]int
	f func()
}

func (o oddHook) OnFrame(interaction.Event) { o.m["n"]++ }

// TestSubscribeNonComparableHook：不可比较的 Hook 也能订阅、收帧、取消。
func TestSubscribeNonComparableHook(t *testing.T) {
	rt, err := Build(serverCfg(), Blueprint{Protocol: newStub(0x80, 0x00), Transport: pnet.NewInProcessTransport()})
	if err != nil {
		t.Fatal(err)
	}
	h := oddHook{m: map[string]int{}, f: func() {}}
	cancel := rt.Subscribe(h)
	rt.Hook().OnFrame(interaction.Event{Dir: "in", Cmd: 0x01})
	if h.m["n"] != 1 {
		t.Fatalf("hook 应收到 1 帧，实际 %d", h.m["n"])
	}
	cancel()
	cancel() // 幂等
	rt.Hook().OnFrame(interaction.Event{Dir: "in", Cmd: 0x01})
	if h.m["n"] != 1 {
		t.Fatalf("取消后不应再收帧，实际 %d", h.m["n"])
	}
}

// TestSubscribeConcurrent：并发订阅/取消与高频 OnFrame 不得产生数据竞争。
func TestSubscribeConcurrent(t *testing.T) {
	rt, err := Build(serverCfg(), Blueprint{Protocol: newStub(0x80, 0x00), Transport: pnet.NewInProcessTransport()})
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
				rt.Hook().OnFrame(interaction.Event{Dir: "in", Cmd: 0x01})
			}
		}
	}()

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				h := &recHook{}
				cancel := rt.Subscribe(h)
				rt.Hook().OnFrame(interaction.Event{Dir: "in", Cmd: 0x02})
				cancel()
			}
		}()
	}
	wg.Wait()
	close(stop)
	// 取消全部订阅后，帧路径上只剩默认日志 Hook。
	rt.feed.mu.RLock()
	got := len(rt.feed.subs)
	rt.feed.mu.RUnlock()
	if got != 0 {
		t.Fatalf("unsubscribe 后剩余订阅者 = %d", got)
	}
}
