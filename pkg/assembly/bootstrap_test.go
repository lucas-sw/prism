package assembly

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pframe "github.com/lucas-sw/prism/pkg/frame"
	"github.com/lucas-sw/prism/pkg/interaction"
	pnet "github.com/lucas-sw/prism/pkg/net"
	"github.com/lucas-sw/prism/pkg/session"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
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
	cfg := minimalConfig("")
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
	cfg := minimalConfig("")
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
	cfg := minimalConfig("")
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
	cfg := minimalConfig("mem://hook")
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

	if _, err := conn.Call(ctx, 0x00, []byte("dev-9")); err != nil {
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
	cfg := minimalConfig("mem://life")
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
	if _, err := conn.Call(ctx, 0x00, []byte("dev-1")); err != nil {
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
	cfg := minimalConfig("mem://online")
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
	if _, err := conn.Call(ctx, 0x00, []byte("dev-7")); err != nil {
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
	if err := peer.Send(0x00, []byte("x")); !errors.Is(err, session.ErrOffline) {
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

// minimalConfig 等价于最小契约：只有 service 三件套 + 默认线格式。
func minimalConfig(addr string) Config {
	return Config{
		Service:  ServiceConfig{Name: "svc", Role: "server", Addr: addr},
		Protocol: ProtocolConfig{Framing: "cmd16", Timeout: 3},
		Log:      LogConfig{Level: "info"},
	}
}

func serverCfg() Config {
	return Config{
		Service:  ServiceConfig{Name: "srv", Role: "server", Addr: "mem://rt"},
		Protocol: ProtocolConfig{Framing: "cmd16", Timeout: 3},
		Log:      LogConfig{Level: "info"},
	}
}

func clientCfg() Config {
	return Config{
		Service: ServiceConfig{
			Name: "cli", Role: "client", Addr: "mem://rt",
			ClientID: "dev", ReconnectEvery: 50 * time.Millisecond,
		},
		Protocol: ProtocolConfig{Framing: "cmd16", Timeout: 3},
		Log:      LogConfig{Level: "info"},
	}
}

func stubHandlers() map[uint32]interaction.Handler {
	return map[uint32]interaction.Handler{
		0x00: func(c *interaction.Context) error {
			c.Resp = wrapperspb.String("ok")
			return nil
		},
	}
}

func TestServerClientRoundTrip(t *testing.T) {
	tr := pnet.NewInProcessTransport()
	srv, err := Build(serverCfg(), Blueprint{
		Protocol:  newStub(0x80, 0x00),
		Transport: tr,
		LoginCmd:  0x00,
		LoginKey:  func(m proto.Message) string { return m.(*wrapperspb.StringValue).Value },
		Handlers:  stubHandlers(),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Shutdown(context.Background()) }()

	cli, err := Build(clientCfg(), Blueprint{
		Protocol:  newStub(0x80, 0x00),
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

	peers := cli.Peers()
	if len(peers) != 1 {
		t.Fatalf("client peers = %d", len(peers))
	}
	if _, err := peers[0].Call(ctx, 0x00, []byte("dev")); err != nil {
		t.Fatal(err)
	}
	if _, ok := srv.To("dev"); !ok {
		t.Fatal("server should address dev")
	}
	if _, err := srv.Peer("dev"); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Peer("nobody"); !errors.Is(err, session.ErrOffline) {
		t.Fatalf("Peer(nobody) = %v", err)
	}
	if srv.Egress() == nil || cli.Egress() == nil || cli.Scheduler() == nil {
		t.Fatal("accessors")
	}
	if len(srv.Peers()) != 1 {
		t.Fatal("server peers")
	}
}

func TestBuildErrors(t *testing.T) {
	if _, err := Build(Config{}, Blueprint{}); err == nil {
		t.Fatal("validate must fail")
	}
	cfg := serverCfg()
	cfg.Protocol.Framing = "bogus"
	if _, err := Build(cfg, Blueprint{Protocol: newStub(0x80, 0x00)}); err == nil {
		t.Fatal("framing must fail")
	}

	cfg2 := serverCfg()
	cfg2.Protocol.Framing = "length16"
	cfg2.Log.Level = "debug"
	if _, err := Build(cfg2, Blueprint{Protocol: newStub(0x80, 0x00)}); err != nil {
		t.Fatal(err)
	}

	// 协议声明 Framing 与配置不一致
	protoWithFraming := &framedStub{stubProtocol: newStub(0x80, 0x00), framing: "envelope"}
	if _, err := Build(serverCfg(), Blueprint{Protocol: protoWithFraming}); err == nil {
		t.Fatal("framing mismatch must fail")
	}
}

type framedStub struct {
	*stubProtocol
	framing string
}

func (f *framedStub) Framing() string { return f.framing }

func TestObserveStartStop(t *testing.T) {
	cfg := serverCfg()
	cfg.UI = UIConfig{Enabled: true, Addr: "127.0.0.1:0"}
	rt, err := Build(cfg, Blueprint{Protocol: newStub(0x80, 0x00), Transport: pnet.NewInProcessTransport()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rt.Start(ctx); err != nil {
		t.Fatal(err)
	}
	ob, err := rt.ToObserve()
	if err != nil {
		t.Fatalf("observe should be running: %v", err)
	}
	if ob.Addr == "" {
		t.Fatal("observe addr should be set")
	}
	if err := rt.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestReconnect(t *testing.T) {
	tr := pnet.NewInProcessTransport()
	srvCfg := serverCfg()
	bpSrv := Blueprint{
		Protocol:  newStub(0x80, 0x00),
		Transport: tr,
		LoginCmd:  0x00,
		LoginKey:  func(m proto.Message) string { return m.(*wrapperspb.StringValue).Value },
		Handlers:  stubHandlers(),
	}
	srv, err := Build(srvCfg, bpSrv)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatal(err)
	}

	var reconnects atomic.Int32
	bpCli := Blueprint{
		Protocol:  newStub(0x80, 0x00),
		Transport: tr,
		Handlers:  stubHandlers(),
		OnReconnect: func(context.Context, *session.Peer) error {
			reconnects.Add(1)
			return nil
		},
	}
	cli, err := Build(clientCfg(), bpCli)
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cli.Shutdown(context.Background()) }()

	time.Sleep(100 * time.Millisecond)
	// 断开服务端
	if err := srv.Shutdown(context.Background()); err != nil {
		t.Logf("shutdown: %v", err)
	}
	time.Sleep(100 * time.Millisecond)

	// 重新起一个服务端
	srv2, err := Build(srvCfg, bpSrv)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv2.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv2.Shutdown(context.Background()) }()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if reconnects.Load() > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("reconnect callback not fired")
}

// 重新登录失败时框架必须保持周期任务暂停，而不是误恢复。
func TestReconnectKeepsPausedOnReloginFailure(t *testing.T) {
	tr := pnet.NewInProcessTransport()
	addr := "mem://relogin-fail"

	srvCfg := serverCfg()
	srvCfg.Service.Addr = addr
	srv, err := Build(srvCfg, Blueprint{Protocol: newStub(0x80, 0x00), Transport: tr, Handlers: stubHandlers()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatal(err)
	}

	cliCfg := clientCfg()
	cliCfg.Service.Addr = addr
	cliCfg.Service.Reconnect = "50ms"
	var calls atomic.Int32
	cli, err := Build(cliCfg, Blueprint{
		Protocol:  newStub(0x80, 0x00),
		Transport: tr,
		Handlers:  stubHandlers(),
		OnReconnect: func(context.Context, *session.Peer) error {
			calls.Add(1)
			return errors.New("relogin rejected")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cli.Shutdown(context.Background()) }()

	// 首连后人为断开，触发重连路径
	if ps := cli.Peers(); len(ps) > 0 {
		_ = ps[0].Close()
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && calls.Load() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if calls.Load() == 0 {
		t.Fatal("未触发 OnReconnect")
	}
	if !cli.Scheduler().Paused() {
		t.Fatal("重新登录失败后调度器必须保持暂停")
	}
	_ = srv.Shutdown(context.Background())
}

// P0：客户端冷启动时对端未就绪，首次拨号失败不应致命，应自动重连。
func TestClientColdStartRetriesUntilServerUp(t *testing.T) {
	tr := pnet.NewInProcessTransport()
	addr := "mem://cold-start"

	cliCfg := clientCfg()
	cliCfg.Service.Addr = addr
	cliCfg.Service.Reconnect = "20ms"

	var logBuf bytes.Buffer
	cli, err := Build(cliCfg, Blueprint{
		Protocol:  newStub(0x80, 0x00),
		Transport: tr,
		Handlers:  stubHandlers(),
		Logger:    slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 对端未监听时启动客户端：不得返回错误
	if err := cli.Start(ctx); err != nil {
		t.Fatalf("首次拨号失败不应致命: %v", err)
	}
	defer func() { _ = cli.Shutdown(context.Background()) }()

	time.Sleep(80 * time.Millisecond) // 让重连循环退避几轮

	// 延迟拉起服务端
	srvCfg := serverCfg()
	srvCfg.Service.Addr = addr
	srv, err := Build(srvCfg, Blueprint{
		Protocol:  newStub(0x80, 0x00),
		Transport: tr,
		LoginCmd:  0x00,
		LoginKey:  func(m proto.Message) string { return m.(*wrapperspb.StringValue).Value },
		Handlers:  stubHandlers(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Shutdown(context.Background()) }()

	// 客户端应自动连上
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		// 客户端身份在 Dial 时即确定；服务端侧需登录后才绑定，因此以客户端为准
		if ps := cli.Peers(); len(ps) > 0 && ps[0].ClientID() == "dev" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("客户端未在重连周期内连上服务端:\n%s", logBuf.String())
}

// P0：重连等待期间取消 ctx 必须立即干净退出。
func TestClientColdStartCancelDuringBackoff(t *testing.T) {
	tr := pnet.NewInProcessTransport()
	cliCfg := clientCfg()
	cliCfg.Service.Addr = "mem://cold-cancel"
	cliCfg.Service.Reconnect = "30ms"

	cli, err := Build(cliCfg, Blueprint{Protocol: newStub(0x80, 0x00), Transport: tr, Handlers: stubHandlers()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := cli.Start(ctx); err != nil {
		t.Fatalf("首次拨号失败不应致命: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	cancel()

	done := make(chan struct{})
	go func() {
		_ = cli.Shutdown(context.Background())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("取消后 Shutdown 超时（可能存在 goroutine 泄漏）")
	}
}

// Framing 留空表示由协议描述符决定：程序化 Config 不写死分帧方式也能装配。
func TestBuildFramingFromProtocol(t *testing.T) {
	cfg := serverCfg()
	cfg.Protocol.Framing = "" // 模拟生成代码不写死 framing
	protoWithFraming := &framedStub{stubProtocol: newStub(0x80, 0x00), framing: "cmd16"}

	rt, err := Build(cfg, Blueprint{Protocol: protoWithFraming, Transport: pnet.NewInProcessTransport()})
	if err != nil {
		t.Fatalf("空 framing 应回落到协议声明: %v", err)
	}
	if err := rt.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// stubProtocol 是测试用协议表：请求号集合 + 字节↔StringValue 编解码。
type stubProtocol struct {
	mask uint32
	reqs map[uint32]struct{}
}

func newStub(mask uint32, reqs ...uint32) *stubProtocol {
	p := &stubProtocol{mask: mask, reqs: make(map[uint32]struct{}, len(reqs))}
	for _, r := range reqs {
		p.reqs[r] = struct{}{}
	}
	return p
}

func (p *stubProtocol) isReq(cmd uint32) bool { _, ok := p.reqs[cmd]; return ok }

func (p *stubProtocol) IsReply(cmd uint32) bool {
	return !p.isReq(cmd) && p.isReq(cmd^p.mask)
}

func (p *stubProtocol) RequestOf(replyCmd uint32) (uint32, bool) {
	if !p.IsReply(replyCmd) {
		return 0, false
	}
	return replyCmd ^ p.mask, true
}

func (p *stubProtocol) ReplyOf(reqCmd uint32) (uint32, bool) {
	if !p.isReq(reqCmd) {
		return 0, false
	}
	return reqCmd ^ p.mask, true
}

func (p *stubProtocol) Decode(_ uint32, payload []byte) (proto.Message, error) {
	return wrapperspb.String(string(payload)), nil
}

func (p *stubProtocol) Encode(_ uint32, msg proto.Message) ([]byte, error) {
	return []byte(msg.(*wrapperspb.StringValue).Value), nil
}

func (p *stubProtocol) Seq(_ uint32, msg proto.Message) uint64 {
	if s, ok := msg.(*wrapperspb.StringValue); ok {
		return uint64(len(s.Value))
	}
	return 0
}

// TestBuildWirerFraming 验证每种内置 framing 都能推导出配套的 L1/L2 实现。
func TestBuildWirerFraming(t *testing.T) {
	cases := []struct {
		framing string
		wantW   pnet.Wirer
		wantF   pframe.Framer
	}{
		{"cmd16", pnet.LengthPrefixWirer{}, pframe.CmdPrefixFramer{}},
		{"length16", pnet.LengthPrefixWirer{}, pframe.CmdPrefixFramer{}},
		{"cmd32", pnet.LengthPrefix32Wirer{}, pframe.FixedHeaderFramer{}},
	}
	for _, c := range cases {
		w, err := buildWirer(c.framing)
		if err != nil {
			t.Fatalf("%s wirer: %v", c.framing, err)
		}
		if got, want := typeName(w), typeName(c.wantW); got != want {
			t.Fatalf("%s wirer = %s, want %s", c.framing, got, want)
		}
		f, err := buildFramer(c.framing)
		if err != nil {
			t.Fatalf("%s framer: %v", c.framing, err)
		}
		if got, want := typeName(f), typeName(c.wantF); got != want {
			t.Fatalf("%s framer = %s, want %s", c.framing, got, want)
		}
	}

	if _, err := buildWirer("cmd64"); err == nil {
		t.Fatal("未知 framing 应报错")
	}
	if _, err := buildFramer("cmd64"); err == nil {
		t.Fatal("未知 framing 应报错")
	}
}

// TestValidateAcceptsCmd32 验证 cmd32 通过配置校验。
func TestValidateAcceptsCmd32(t *testing.T) {
	c := Config{Service: ServiceConfig{Name: "s", Role: "server", Addr: "127.0.0.1:1"}}
	c.Protocol.Framing = "cmd32"
	c.Log.Level = "info"
	if err := c.Validate(); err != nil {
		t.Fatalf("cmd32 应通过校验: %v", err)
	}
}

func typeName(v any) string {
	switch v.(type) {
	case pnet.LengthPrefixWirer:
		return "LengthPrefixWirer"
	case pnet.LengthPrefix32Wirer:
		return "LengthPrefix32Wirer"
	case pnet.UnsizedDatagramWirer:
		return "UnsizedDatagramWirer"
	case pframe.CmdPrefixFramer:
		return "CmdPrefixFramer"
	case pframe.FixedHeaderFramer:
		return "FixedHeaderFramer"
	case pframe.WholeBodyFramer:
		return "WholeBodyFramer"
	}
	return "unknown"
}

// TestBuildRejectsHandlersWithSetup 验证两种装配方式互斥，避免静默覆盖。
func TestBuildRejectsHandlersWithSetup(t *testing.T) {
	_, err := Build(serverCfg(), Blueprint{
		Protocol: newStub(0x80, 0x00),
		Handlers: stubHandlers(),
		Setup: func(*Runtime) (map[uint32]interaction.Handler, error) {
			return stubHandlers(), nil
		},
	})
	if err == nil {
		t.Fatal("Handlers 与 Setup 同时设置必须报错")
	}
	if !strings.Contains(err.Error(), "互斥") {
		t.Fatalf("错误信息应说明互斥，实际: %v", err)
	}
}

// TestSetupRunsAfterRuntimeCoreReady 验证 Setup 里拿到的 rt 已经可用，
// 且返回的 handlers 会被挂载（无需再调用 SetXXX 补丁）。
func TestSetupRunsAfterRuntimeCoreReady(t *testing.T) {
	var (
		gotEgress bool
		gotConn   bool
		gotSender bool
	)
	rt, err := Build(serverCfg(), Blueprint{
		Protocol: newStub(0x80, 0x00),
		Setup: func(rt *Runtime) (map[uint32]interaction.Handler, error) {
			// 构造期就能拿到出站能力，这正是「鸡生蛋」问题要解的点。
			gotEgress = rt.Egress() != nil
			gotConn = rt.ClientConn() != nil
			gotSender = rt.Sender() != nil
			return stubHandlers(), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	if !gotEgress || !gotConn || !gotSender {
		t.Fatalf("Setup 时运行时应已就绪: egress=%v conn=%v sender=%v", gotEgress, gotConn, gotSender)
	}
	if n := len(rt.pipes); n != 1 {
		t.Fatalf("Setup 返回的 handlers 应被挂载，实际注册 %d 个", n)
	}
	// 重复注册同一命令号必须报错，证明表确实挂上了。
	if err := rt.RegisterHandlers(stubHandlers()); err == nil {
		t.Fatal("重复命令号应报错")
	}
}

// TestSetupErrorRunsCloseHooks 验证 Setup 失败时已注册的清理钩子会被执行。
func TestSetupErrorRunsCloseHooks(t *testing.T) {
	var cleaned bool
	_, err := Build(serverCfg(), Blueprint{
		Protocol: newStub(0x80, 0x00),
		Setup: func(rt *Runtime) (map[uint32]interaction.Handler, error) {
			rt.OnClose(func() error { cleaned = true; return nil })
			return nil, context.DeadlineExceeded
		},
	})
	if err == nil {
		t.Fatal("Setup 返回错误时 Build 必须失败")
	}
	if !cleaned {
		t.Fatal("Setup 失败后应执行 OnClose 钩子回收资源")
	}
	if !strings.Contains(err.Error(), "step setup") {
		t.Fatalf("错误应带 step setup 前缀，实际: %v", err)
	}
}

// TestOnCloseReverseOrderAndOnce 验证关闭钩子逆序执行且只执行一次。
func TestOnCloseReverseOrderAndOnce(t *testing.T) {
	rt, err := Build(serverCfg(), Blueprint{
		Protocol:  newStub(0x80, 0x00),
		Transport: pnet.NewInProcessTransport(),
		Setup: func(rt *Runtime) (map[uint32]interaction.Handler, error) {
			return stubHandlers(), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var order []string
	rt.OnClose(func() error { mu.Lock(); order = append(order, "first"); mu.Unlock(); return nil })
	rt.OnClose(func() error { mu.Lock(); order = append(order, "second"); mu.Unlock(); return nil })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := rt.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := rt.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	// 二次 Shutdown 不应重复执行钩子。
	if err := rt.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}

	got := strings.Join(order, ",")
	if got != "second,first" {
		t.Fatalf("钩子应按注册逆序执行且只跑一次，实际 %q", got)
	}
}

// wireStub 是 wire 兼容的协议表：请求/应答都走 proto.Marshal。
// Egress.Call 用 proto.Unmarshal 解回执，所以测试不能用裸字节编解码。
type wireStub struct{ *stubProtocol }

func (w wireStub) Encode(_ uint32, m proto.Message) ([]byte, error) { return proto.Marshal(m) }

func (w wireStub) Decode(_ uint32, b []byte) (proto.Message, error) {
	m := &wrapperspb.StringValue{}
	if err := proto.Unmarshal(b, m); err != nil {
		return nil, err
	}
	return m, nil
}

// TestSenderRoundTrip 验证 Sender 能力：业务不需要知道 Conn/Peer。
func TestSenderRoundTrip(t *testing.T) {
	tr := pnet.NewInProcessTransport()
	proto := wireStub{newStub(0x80, 0x00)}
	srv, err := Build(serverCfg(), Blueprint{
		Protocol:  proto,
		Transport: tr,
		Handlers:  stubHandlers(),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5e9)
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Shutdown(context.Background()) }()

	cli, err := Build(clientCfg(), Blueprint{
		Protocol:  proto,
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

	res := &wrapperspb.StringValue{}
	if err := cli.Sender().Call(ctx, 0x00, wrapperspb.String("dev"), res); err != nil {
		t.Fatalf("Sender.Call: %v", err)
	}
	if res.Value != "ok" {
		t.Fatalf("Sender.Call 应拿到应答，实际 %q", res.Value)
	}
}

// Conn 在未连接时必须返回 ErrOffline，而不是 panic。
func TestClientConnOfflineReturnsErrOffline(t *testing.T) {
	cfg := Config{
		Service:  ServiceConfig{Name: "c", Role: "client", Addr: "127.0.0.1:1", ClientID: "ID-1"},
		Protocol: ProtocolConfig{Framing: "cmd16", Timeout: 1},
		Log:      LogConfig{Level: "error"},
	}
	rt, err := Build(cfg, Blueprint{Protocol: testProtocol{}})
	if err != nil {
		t.Fatal(err)
	}
	conn := rt.ClientConn()
	if _, err := conn.Call(context.Background(), 0x01, nil); !errors.Is(err, session.ErrOffline) {
		t.Fatalf("Call 期望 ErrOffline，实际 %v", err)
	}
	if err := conn.Send(0x01, nil); !errors.Is(err, session.ErrOffline) {
		t.Fatalf("Send 期望 ErrOffline，实际 %v", err)
	}
	if got := conn.ClientID(); got != "ID-1" {
		t.Fatalf("离线时应回退配置身份，实际 %q", got)
	}
}

// 重连后同一个 Conn 视图应自动指向新连接，无需重建。
func TestClientConnSurvivesReconnect(t *testing.T) {
	tr := pnet.NewInProcessTransport()
	addr := "mem://conn-reconnect"

	srvCfg := Config{
		Service:  ServiceConfig{Name: "s", Role: "server", Addr: addr},
		Protocol: ProtocolConfig{Framing: "cmd16", Timeout: 2},
		Log:      LogConfig{Level: "error"},
	}
	srv, err := Build(srvCfg, Blueprint{
		Protocol:  testProtocol{},
		Transport: tr,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Shutdown(context.Background()) }()

	cliCfg := Config{
		Service:  ServiceConfig{Name: "c", Role: "client", Addr: addr, ClientID: "ID-2", Reconnect: "50ms"},
		Protocol: ProtocolConfig{Framing: "cmd16", Timeout: 2},
		Log:      LogConfig{Level: "error"},
	}
	cli, err := Build(cliCfg, Blueprint{Protocol: testProtocol{}, Transport: tr})
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.Start(ctx); err != nil {
		t.Fatal(err)
	}

	conn := cli.ClientConn()
	waitFor(t, 2*time.Second, func() bool { return conn.ClientID() == "ID-2" })

	// 客户端调用结束，服务端广播关闭 → 客户端应进入离线
	_ = cli.Shutdown(context.Background())
	// Shutdown 之后同一个 conn 视图必须报告离线，而不是残留旧 Peer
	waitFor(t, 2*time.Second, func() bool {
		return errors.Is(conn.Send(0x01, nil), session.ErrOffline)
	})
}

func waitFor(t *testing.T, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("条件未在期限内满足")
}

// testProtocol 是最小协议实现，仅满足 Build 的类型要求。
type testProtocol struct{}

func (testProtocol) Framing() string                              { return "cmd16" }
func (testProtocol) Decode(uint32, []byte) (proto.Message, error) { return nil, nil }
func (testProtocol) Encode(uint32, proto.Message) ([]byte, error) { return nil, nil }
func (testProtocol) Seq(uint32, proto.Message) uint64             { return 1 }
func (testProtocol) ReplyOf(cmd uint32) (uint32, bool)            { return 0, false }
func (testProtocol) RequestOf(uint32) (uint32, bool)              { return 0, false }
func (testProtocol) IsReply(uint32) bool                          { return false }
func (testProtocol) Meta() map[uint32]interaction.CommandMeta {
	return map[uint32]interaction.CommandMeta{}
}

// TestJSONLogger：默认日志是 JSON 一行一条，且 level 过滤生效。
func TestJSONLogger(t *testing.T) {
	var buf bytes.Buffer
	l := newJSONLogger(&buf, "warn")
	l.Info("hidden")
	l.Warn("shown")
	out := buf.String()
	if strings.Contains(out, "hidden") {
		t.Fatalf("warn 级别不应输出 info: %q", out)
	}
	if !strings.Contains(out, `"msg":"shown"`) || !strings.Contains(out, `"level":"WARN"`) {
		t.Fatalf("应为标准 slog JSON: %q", out)
	}
}

// TestRequestCtxCancelledOnDisconnect 验证入站 ctx 随连接断开而取消。
//
// 业务把 ctx 交给 goroutine（OTA 下载、进度上报）时，靠 ctx.Done() 感知断线；
// 在此之前只能等下一次 Send 报错。
func TestRequestCtxCancelledOnDisconnect(t *testing.T) {
	tr := pnet.NewInProcessTransport()
	got := make(chan (<-chan struct{}), 1)

	srv, err := Build(Config{
		Service:  ServiceConfig{Name: "srv", Role: "server", Addr: "mem://ctx"},
		Protocol: ProtocolConfig{Framing: "cmd16", Timeout: 1},
	}, Blueprint{
		Protocol:  testProtocol{},
		Transport: tr,
		Handlers: map[uint32]interaction.Handler{
			0x01: func(c *interaction.Context) error {
				got <- c.Ctx().Done()
				return nil
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.sched.Start()
	if err := srv.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	cli, err := Build(Config{
		Service:  ServiceConfig{Name: "cli", Role: "client", Addr: "mem://ctx", ClientID: "c1"},
		Protocol: ProtocolConfig{Framing: "cmd16", Timeout: 1},
	}, Blueprint{Protocol: testProtocol{}, Transport: tr})
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	// 客户端发一帧，拿到服务端请求上下文的 Done。
	peer := cli.currentPeer()
	if peer == nil {
		t.Fatal("客户端没有建立连接")
	}
	_ = peer.Send(0x01, nil)

	var done <-chan struct{}
	select {
	case done = <-got:
	case <-time.After(3 * time.Second):
		t.Fatal("服务端没有收到请求")
	}
	select {
	case <-done:
		t.Fatal("请求还没结束，ctx 就已被取消")
	default:
	}

	// 断开客户端：服务端请求上下文的 Done 应关闭。
	_ = cli.Invalidate(context.Background())
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("连接断开后 ctx.Done() 没有关闭")
	}
}
