package assembly

import (
	"context"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/lucas-sw/prism/pkg/interaction"
	pnet "github.com/lucas-sw/prism/pkg/net"
	"github.com/lucas-sw/prism/pkg/session"
)

// TestClientLeaseTriggersRelogin：客户端租约过期 → 自动重连并重新登录。
func TestClientLeaseTriggersRelogin(t *testing.T) {
	tr := pnet.NewInProcessTransport()
	protoTbl := newStub(0x80, 0x00)

	// 服务端
	srvCfg := minimalConfig("mem://lease-relogin")
	srvCfg.Service.Name = "srv"
	srv, err := Build(srvCfg, Blueprint{Protocol: protoTbl, Transport: tr})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Shutdown(context.Background()) }()

	// 客户端：Lease 生效但未配置 reconnect（应自动开启），OnReconnect 即重新登录
	relogin := make(chan struct{}, 4)
	cliCfg := Config{
		Service:  ServiceConfig{Name: "cli", Role: "client", Addr: "mem://lease-relogin", ClientID: "dev-lease"},
		Protocol: ProtocolConfig{Framing: "cmd16", Timeout: 3},
		Log:      LogConfig{Level: "error"},
	}
	cli, err := Build(cliCfg, Blueprint{
		Protocol:  protoTbl,
		Transport: tr,
		Handlers: map[uint32]interaction.Handler{
			0x00: func(c *interaction.Context) error { c.Resp = wrapperspb.String("ok"); return nil },
		},
		Lease: 120 * time.Millisecond,
		OnReconnect: func(ctx context.Context, p *session.Peer) error {
			relogin <- struct{}{}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cli.Shutdown(context.Background()) }()

	select {
	case <-relogin:
	case <-time.After(3 * time.Second):
		t.Fatal("租约过期后没有重新登录")
	}
}
