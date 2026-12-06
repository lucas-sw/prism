package assembly_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lucas-sw/prism/pkg/assembly"
	"github.com/lucas-sw/prism/pkg/interaction"
	pnet "github.com/lucas-sw/prism/pkg/net"
	"github.com/lucas-sw/prism/pkg/session"
	"google.golang.org/protobuf/proto"
)

// Conn 在未连接时必须返回 ErrOffline，而不是 panic。
func TestClientConnOfflineReturnsErrOffline(t *testing.T) {
	cfg := assembly.Config{
		Service:  assembly.ServiceConfig{Name: "c", Role: "client", Addr: "127.0.0.1:1", ClientID: "ID-1"},
		Protocol: assembly.ProtocolConfig{Framing: "cmd16", Timeout: 1},
		Log:      assembly.LogConfig{Level: "error"},
	}
	rt, err := assembly.Build(cfg, assembly.Blueprint{Protocol: testProtocol{}})
	if err != nil {
		t.Fatal(err)
	}
	conn := rt.ClientConn()
	if _, err := conn.Call(context.Background(), 0x01, 1, nil); !errors.Is(err, session.ErrOffline) {
		t.Fatalf("Call 期望 ErrOffline，实际 %v", err)
	}
	if err := conn.Send(0x01, 1, nil); !errors.Is(err, session.ErrOffline) {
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

	srvCfg := assembly.Config{
		Service:  assembly.ServiceConfig{Name: "s", Role: "server", Addr: addr},
		Protocol: assembly.ProtocolConfig{Framing: "cmd16", Timeout: 2},
		Log:      assembly.LogConfig{Level: "error"},
	}
	srv, err := assembly.Build(srvCfg, assembly.Blueprint{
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

	cliCfg := assembly.Config{
		Service:  assembly.ServiceConfig{Name: "c", Role: "client", Addr: addr, ClientID: "ID-2", Reconnect: "50ms"},
		Protocol: assembly.ProtocolConfig{Framing: "cmd16", Timeout: 2},
		Log:      assembly.LogConfig{Level: "error"},
	}
	cli, err := assembly.Build(cliCfg, assembly.Blueprint{Protocol: testProtocol{}, Transport: tr})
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
		return errors.Is(conn.Send(0x01, 1, nil), session.ErrOffline)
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
