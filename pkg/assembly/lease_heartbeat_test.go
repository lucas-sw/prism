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

// TestHeartbeatKeepsLeaseAlive：持续有入站/出站活动时租约不应误杀。
//
// 矩阵中的「心跳」一列：客户端每 40ms 发一帧，lease=150ms，
// 持续 600ms 不应触发重连。
func TestHeartbeatKeepsLeaseAlive(t *testing.T) {
	tr := pnet.NewInProcessTransport()
	protoTbl := newStub(0x80, 0x00)

	srvCfg := minimalConfig("mem://hb")
	srvCfg.Service.Name = "srv"
	srv, err := Build(srvCfg, Blueprint{
		Protocol:  protoTbl,
		Transport: tr,
		Handlers: map[uint32]interaction.Handler{
			// 收到 ping(0x00) 回 pong(0x80)，让客户端有入站帧续约。
			0x00: func(c *interaction.Context) error { c.Resp = wrapperspb.String("pong"); return nil },
		},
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

	relogin := make(chan struct{}, 4)
	cliCfg := Config{
		Service:  ServiceConfig{Name: "cli", Role: "client", Addr: "mem://hb", ClientID: "dev-hb"},
		Protocol: ProtocolConfig{Framing: "cmd16", Timeout: 3},
		Log:      LogConfig{Level: "error"},
	}
	cli, err := Build(cliCfg, Blueprint{
		Protocol:  protoTbl,
		Transport: tr,
		Handlers: map[uint32]interaction.Handler{
			0x00: func(c *interaction.Context) error { c.Resp = wrapperspb.String("ok"); return nil },
		},
		Lease:       150 * time.Millisecond,
		OnReconnect: func(context.Context, *session.Peer) error { relogin <- struct{}{}; return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cli.Shutdown(context.Background()) }()

	// 心跳：每 40ms 发一帧，持续 600ms
	done := make(chan struct{})
	go func() {
		defer close(done)
		tk := time.NewTicker(40 * time.Millisecond)
		defer tk.Stop()
		for i := 0; i < 15; i++ {
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
			}
			cli.mu.RLock()
			p := cli.peer
			cli.mu.RUnlock()
			if p != nil {
				_ = p.Send(0x00, []byte("hb"))
			}
		}
	}()
	<-done

	select {
	case <-relogin:
		t.Fatal("心跳期间不应重连")
	default:
	}
}
