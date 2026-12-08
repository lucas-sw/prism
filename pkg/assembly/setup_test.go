package assembly

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/lucas-sw/prism/pkg/interaction"
	pnet "github.com/lucas-sw/prism/pkg/net"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// TestBuildRejectsHandlersWithSetup 验证两种装配方式互斥，避免静默覆盖。
func TestBuildRejectsHandlersWithSetup(t *testing.T) {
	_, err := Build(mustParse(t, serverTOML), Blueprint{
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
	rt, err := Build(mustParse(t, serverTOML), Blueprint{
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
	_, err := Build(mustParse(t, serverTOML), Blueprint{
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
	rt, err := Build(mustParse(t, serverTOML), Blueprint{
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
	srv, err := Build(mustParse(t, serverTOML), Blueprint{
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

	cli, err := Build(mustParse(t, clientTOML), Blueprint{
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
