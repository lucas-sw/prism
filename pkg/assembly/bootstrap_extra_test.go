package assembly

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lucas-sw/prism/pkg/interaction"
	pnet "github.com/lucas-sw/prism/pkg/net"
	"github.com/lucas-sw/prism/pkg/session"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func mustParse(t *testing.T, body string) Config {
	t.Helper()
	c, err := Parse([]byte(body))
	if err != nil {
		t.Fatalf("parse: %v\n%s", err, body)
	}
	return c
}

const (
	serverTOML = `
[service]
name = "srv"
role = "server"
addr = "mem://rt"
[protocol]
framing = "cmd16"
timeout = 3
[log]
level = "info"
`
	clientTOML = `
[service]
name = "cli"
role = "client"
addr = "mem://rt"
client_id = "dev"
reconnect = "50ms"
[protocol]
framing = "cmd16"
timeout = 3
[log]
level = "info"
`
)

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
	srv, err := Build(mustParse(t, serverTOML), Blueprint{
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

	cli, err := Build(mustParse(t, clientTOML), Blueprint{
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
	if _, err := peers[0].Call(ctx, 0x00, 0, []byte("dev")); err != nil {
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
	cfg := mustParse(t, serverTOML)
	cfg.Protocol.Framing = "bogus"
	if _, err := Build(cfg, Blueprint{Protocol: newStub(0x80, 0x00)}); err == nil {
		t.Fatal("framing must fail")
	}

	cfg2 := mustParse(t, serverTOML)
	cfg2.Protocol.Framing = "length16"
	cfg2.Log.Level = "debug"
	if _, err := Build(cfg2, Blueprint{Protocol: newStub(0x80, 0x00)}); err != nil {
		t.Fatal(err)
	}

	// 协议声明 Framing 与配置不一致
	protoWithFraming := &framedStub{stubProtocol: newStub(0x80, 0x00), framing: "envelope"}
	if _, err := Build(mustParse(t, serverTOML), Blueprint{Protocol: protoWithFraming}); err == nil {
		t.Fatal("framing mismatch must fail")
	}
}

type framedStub struct {
	*stubProtocol
	framing string
}

func (f *framedStub) Framing() string { return f.framing }

func TestObserveStartStop(t *testing.T) {
	body := serverTOML + "\n[ui]\naddr = \"127.0.0.1:0\"\n"
	cfg := mustParse(t, body)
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
	srvCfg := mustParse(t, serverTOML)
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
	cli, err := Build(mustParse(t, clientTOML), bpCli)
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

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "c.toml")
	if err := os.WriteFile(p, []byte(serverTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(filepath.Join(dir, "missing.toml")); err == nil {
		t.Fatal("missing file must fail")
	}
}

// 重新登录失败时框架必须保持周期任务暂停，而不是误恢复。
func TestReconnectKeepsPausedOnReloginFailure(t *testing.T) {
	tr := pnet.NewInProcessTransport()
	addr := "mem://relogin-fail"

	srvCfg := mustParse(t, serverTOML)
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

	cliCfg := mustParse(t, clientTOML)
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

	cliCfg := mustParse(t, clientTOML)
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
	srvCfg := mustParse(t, serverTOML)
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
	cliCfg := mustParse(t, clientTOML)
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
	cfg := mustParse(t, serverTOML)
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
