package assembly

import (
	"context"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/lucas-sw/prism/pkg/interaction"
	pnet "github.com/lucas-sw/prism/pkg/net"
	"github.com/lucas-sw/prism/pkg/session"
	"github.com/lucas-sw/prism/pkg/wire"
)

// TestLeaseExpiresIdlePeer：超过租约没有入站帧 → 判定离线，原因 lease。
func TestLeaseExpiresIdlePeer(t *testing.T) {
	cfg := minimalConfig("mem://lease")
	tr := pnet.NewInProcessTransport()
	protoTbl := newStub(0x80, 0x00)

	reasons := make(chan string, 4)
	offline := make(chan string, 4)
	rt, err := Build(cfg, Blueprint{
		Protocol:  protoTbl,
		Transport: tr,
		LoginCmd:  0x00,
		LoginKey:  func(m proto.Message) string { return m.(*wrapperspb.StringValue).Value },
		Handlers: map[uint32]interaction.Handler{
			0x00: func(c *interaction.Context) error { c.Resp = wrapperspb.String("ok"); return nil },
		},
		Lease:     120 * time.Millisecond,
		OnOffline: func(id string) { offline <- id },
		OnOfflineReason: func(id, reason string) {
			if id == "dev-lease" {
				reasons <- reason
			}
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

	conn, err := session.Dial(tr, "mem://lease", wire.Cmd16, protoTbl, "",
		func(*session.Peer) map[uint32]session.HandlerFunc { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Call(ctx, 0x00, []byte("dev-lease")); err != nil {
		t.Fatal(err)
	}

	select {
	case r := <-reasons:
		if r != "lease" {
			t.Fatalf("reason=%q, want lease", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("租约到期未触发离线")
	}

	// 必须同时剔除注册表，否则 Devices() 仍会包含它。
	select {
	case id := <-offline:
		if id != "dev-lease" {
			t.Fatalf("OnOffline id=%q", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("租约到期未触发 OnOffline")
	}
	if _, err := rt.Peer("dev-lease"); err == nil {
		t.Fatal("租约到期后设备仍在线")
	}
}
