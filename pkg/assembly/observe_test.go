package assembly

import (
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
	cfg := mustParse(t, serverTOML)
	rt, err := Build(cfg, Blueprint{Protocol: newStub(0x80, 0x00), Transport: pnet.NewInProcessTransport()})
	if err != nil {
		t.Fatal(err)
	}
	a, b := &recHook{}, &recHook{}
	if !rt.Subscribe(a) {
		t.Fatal("first subscribe should succeed")
	}
	if rt.Subscribe(a) {
		t.Fatal("duplicate subscribe should be ignored")
	}
	if !rt.Subscribe(b) {
		t.Fatal("second subscribe should succeed")
	}

	ev := interaction.Event{Dir: "in", Cmd: 0x10, ClientID: "C1"}
	rt.Hook().OnFrame(ev)
	if len(a.all()) != 1 || len(b.all()) != 1 {
		t.Fatalf("expect both subscribers got 1 event, got %d / %d", len(a.all()), len(b.all()))
	}

	if !rt.Unsubscribe(a) {
		t.Fatal("unsubscribe should succeed")
	}
	if rt.Unsubscribe(a) {
		t.Fatal("double unsubscribe should fail")
	}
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
	cfg := mustParse(t, serverTOML)
	rt, err := Build(cfg, Blueprint{Protocol: newStub(0x80, 0x00), Transport: pnet.NewInProcessTransport(), Hook: inner})
	if err != nil {
		t.Fatal(err)
	}
	sub := &recHook{}
	if rt.Subscribe(sub) != true {
		t.Fatal("subscribe")
	}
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
	cfg := mustParse(t, serverTOML)
	rt, err := Build(cfg, Blueprint{Protocol: newStub(0x80, 0x00), Transport: pnet.NewInProcessTransport()})
	if err != nil {
		t.Fatal(err)
	}
	h := &recHook{}
	rt.Subscribe(h)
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
	cfg := mustParse(t, serverTOML)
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
	cfg := mustParse(t, serverTOML)
	rt, err := Build(cfg, Blueprint{Protocol: newStub(0x80, 0x00), Transport: pnet.NewInProcessTransport()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.ToObserve(); err == nil {
		t.Fatal("observe must be disabled without [ui]")
	}
}

func TestObserveEndpoint(t *testing.T) {
	body := serverTOML + "\n[ui]\naddr = \"127.0.0.1:0\"\n"
	cfg := mustParse(t, body)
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
	rt.Hook().OnFrame(interaction.Event{Dir: "in", Cmd: 0x10, Msg: "BootNotificationReq", ClientID: "CP-1", Seq: 7})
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

func TestUIConfigValidation(t *testing.T) {
	cases := []struct {
		name string
		body string
		ok   bool
	}{
		{"addr 缺省", serverTOML, true},
		{"addr 隐含 enabled", serverTOML + "\n[ui]\naddr = \"127.0.0.1:19300\"\n", true},
		{"显式 enabled", serverTOML + "\n[ui]\nenabled = true\naddr = \"0.0.0.0:19300\"\n", true},
		{"enabled 无 addr", serverTOML + "\n[ui]\nenabled = true\n", false},
		{"addr 非法", serverTOML + "\n[ui]\naddr = \"19300\"\n", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Parse([]byte(c.body))
			if c.ok && err != nil {
				t.Fatal(err)
			}
			if !c.ok && err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestNewHookChain(t *testing.T) {
	var buf strings.Builder
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	inner := &recHook{}
	h := NewHook(inner, log, "info", map[uint32]time.Duration{0x11: time.Second}, map[uint32]bool{})
	h.OnFrame(interaction.Event{Dir: "in", Cmd: 0x11, Msg: "hb", Dur: time.Millisecond})
	if len(inner.all()) != 1 {
		t.Fatal("inner hook must receive the frame")
	}
	if !strings.Contains(buf.String(), "pulse") {
		t.Fatalf("default log hook should still print pulse line, got %q", buf.String())
	}

	// 无订阅者时也不 panic
	NewHook(nil, log, "warn", nil, nil).OnFrame(interaction.Event{Cmd: 0x01})
}

// 入站帧必须经过订阅者：pipeline/egress 若在 feed 之前构造就会绕过去。
func TestInboundFramesReachSubscribers(t *testing.T) {
	cfg := mustParse(t, serverTOML)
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
	srv.Subscribe(got)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Shutdown(context.Background()) }()

	cli, err := Build(mustParse(t, clientTOML), Blueprint{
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
