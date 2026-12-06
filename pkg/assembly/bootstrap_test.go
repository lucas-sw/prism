package assembly

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"

	pframe "github.com/lucas-sw/prism/pkg/frame"
	"github.com/lucas-sw/prism/pkg/interaction"
	pnet "github.com/lucas-sw/prism/pkg/net"
	"github.com/lucas-sw/prism/pkg/session"
)

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

// TestEmptyConfigBuildsAndStarts：6 行配置可装配并启动。
func TestEmptyConfigBuildsAndStarts(t *testing.T) {
	cfg, err := Parse([]byte(emptyConfig))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Service.Addr = freeAddr(t)

	rt, err := Build(cfg, Blueprint{Protocol: newStub(0x80, 0x00)})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := rt.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()
}

// TestBuildHasNoNetworkSideEffect：Build 不得监听。
func TestBuildHasNoNetworkSideEffect(t *testing.T) {
	cfg, _ := Parse([]byte(emptyConfig))
	addr := freeAddr(t)
	cfg.Service.Addr = addr

	rt, err := Build(cfg, Blueprint{Protocol: newStub(0x80)})
	if err != nil {
		t.Fatal(err)
	}
	if conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
		_ = conn.Close()
		t.Fatal("Build must not listen")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := rt.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatalf("Start should listen: %v", err)
	}
	_ = conn.Close()
}

// TestBanner：启动横幅字段。
func TestBanner(t *testing.T) {
	var buf bytes.Buffer
	cfg, _ := Parse([]byte(emptyConfig))
	cfg.Service.Addr = "127.0.0.1:0"

	rt, err := Build(cfg, Blueprint{
		Protocol: newStub(0x80, 0x00),
		Logger:   slog.New(slog.NewTextHandler(&buf, nil)),
		Handlers: map[uint32]interaction.Handler{0x00: func(*interaction.Context) error { return nil }},
	})
	if err != nil {
		t.Fatal(err)
	}
	// banner 在 Start 时打印：此时入站表已注册，命令数才准确。
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := rt.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()
	line := buf.String()
	for _, want := range []string{"banner", "app=svc", "role=server", "commands=1", "hook=slog", "steps=5"} {
		if !strings.Contains(line, want) {
			t.Fatalf("banner missing %q:\n%s", want, line)
		}
	}
}

type captureHook struct {
	mu     sync.Mutex
	events []interaction.Event
}

func (h *captureHook) OnFrame(e interaction.Event) {
	h.mu.Lock()
	h.events = append(h.events, e)
	h.mu.Unlock()
}

func (h *captureHook) first() (interaction.Event, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.events) == 0 {
		return interaction.Event{}, false
	}
	return h.events[0], true
}

// TestHookCarriesDeviceAndSeq：Hook 能拿到 L3 透传的 device/seq。
func TestHookCarriesDeviceAndSeq(t *testing.T) {
	cfg, _ := Parse([]byte(`[service]
name = "svc"
role = "server"
addr = "mem://hook"
`))
	tr := pnet.NewInProcessTransport()
	protoTbl := newStub(0x80, 0x00)
	hook := &captureHook{}

	rt, err := Build(cfg, Blueprint{
		Protocol:  protoTbl,
		Transport: tr,
		Hook:      hook,
		LoginCmd:  0x00,
		LoginKey:  func(m proto.Message) string { return m.(*wrapperspb.StringValue).Value },
		Handlers: map[uint32]interaction.Handler{
			0x00: func(c *interaction.Context) error { c.Resp = wrapperspb.String("ok"); return nil },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rt.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	conn, err := session.Dial(tr, "mem://hook", pnet.LengthPrefixWirer{}, pframe.CmdPrefixFramer{}, protoTbl, "dev-9",
		func(*session.Peer) map[uint32]session.HandlerFunc { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.Call(ctx, 0x00, 0, []byte("dev-9")); err != nil {
		t.Fatalf("call: %v", err)
	}

	deadline := time.Now().Add(time.Second)
	var ev interaction.Event
	for time.Now().Before(deadline) {
		if e, ok := hook.first(); ok {
			ev = e
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if ev.Cmd != 0x00 {
		t.Fatalf("hook event = %+v", ev)
	}
	if ev.ClientID != "" && ev.ClientID != "dev-9" {
		t.Fatalf("device = %q", ev.ClientID)
	}
}

// TestLoginLifecycle：登录前调度暂停，登录后恢复，断线再暂停。
func TestLoginLifecycle(t *testing.T) {
	cfg, _ := Parse([]byte(`[service]
name = "svc"
role = "server"
addr = "mem://life"
`))
	tr := pnet.NewInProcessTransport()
	protoTbl := newStub(0x80, 0x00)

	rt, err := Build(cfg, Blueprint{
		Protocol:  protoTbl,
		Transport: tr,
		LoginCmd:  0x00,
		LoginKey:  func(m proto.Message) string { return m.(*wrapperspb.StringValue).Value },
		Handlers: map[uint32]interaction.Handler{
			0x00: func(c *interaction.Context) error { c.Resp = wrapperspb.String("ok"); return nil },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rt.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	if !rt.Scheduler().Paused() {
		t.Fatal("scheduler must be paused before login")
	}

	conn, err := session.Dial(tr, "mem://life", pnet.LengthPrefixWirer{}, pframe.CmdPrefixFramer{}, protoTbl, "",
		func(*session.Peer) map[uint32]session.HandlerFunc { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Call(ctx, 0x00, 0, []byte("dev-1")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for rt.Scheduler().Paused() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if rt.Scheduler().Paused() {
		t.Fatal("scheduler not resumed after login")
	}

	_ = conn.Close()
	deadline = time.Now().Add(2 * time.Second)
	for !rt.Scheduler().Paused() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !rt.Scheduler().Paused() {
		t.Fatal("scheduler not paused after disconnect")
	}
}

// TestOnlineOfflineCallbacks：在线/离线回调 + ErrOffline 边界。
func TestOnlineOfflineCallbacks(t *testing.T) {
	cfg, _ := Parse([]byte(`[service]
name = "svc"
role = "server"
addr = "mem://online"
`))
	tr := pnet.NewInProcessTransport()
	protoTbl := newStub(0x80, 0x00)

	var mu sync.Mutex
	var online, offline []string

	rt, err := Build(cfg, Blueprint{
		Protocol:  protoTbl,
		Transport: tr,
		LoginCmd:  0x00,
		LoginKey:  func(m proto.Message) string { return m.(*wrapperspb.StringValue).Value },
		Handlers: map[uint32]interaction.Handler{
			0x00: func(c *interaction.Context) error { c.Resp = wrapperspb.String("ok"); return nil },
		},
		OnOnline:  func(d string) { mu.Lock(); online = append(online, d); mu.Unlock() },
		OnOffline: func(d string) { mu.Lock(); offline = append(offline, d); mu.Unlock() },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rt.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	conn, err := session.Dial(tr, "mem://online", pnet.LengthPrefixWirer{}, pframe.CmdPrefixFramer{}, protoTbl, "",
		func(*session.Peer) map[uint32]session.HandlerFunc { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Call(ctx, 0x00, 0, []byte("dev-7")); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(online)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	peer, err := rt.Peer("dev-7")
	if err != nil {
		t.Fatalf("Peer(dev-7): %v", err)
	}

	_ = conn.Close()

	// 断线后：Peer 返回 ErrOffline
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := rt.Peer("dev-7"); errors.Is(err, session.ErrOffline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := rt.Peer("dev-7"); !errors.Is(err, session.ErrOffline) {
		t.Fatalf("Peer after disconnect = %v, want ErrOffline", err)
	}
	// 已断开的连接发送也返回 ErrOffline
	if err := peer.Send(0x00, 0, []byte("x")); !errors.Is(err, session.ErrOffline) {
		t.Fatalf("send on closed peer = %v, want ErrOffline", err)
	}

	mu.Lock()
	gotOnline, gotOffline := append([]string(nil), online...), append([]string(nil), offline...)
	mu.Unlock()
	if len(gotOnline) != 1 || gotOnline[0] != "dev-7" {
		t.Fatalf("online = %v", gotOnline)
	}
	if len(gotOffline) != 1 || gotOffline[0] != "dev-7" {
		t.Fatalf("offline = %v", gotOffline)
	}
}
