package session_test

import (
	"context"
	"errors"
	"testing"
	"time"

	pframe "github.com/lucas-sw/prism/pkg/frame"
	pnet "github.com/lucas-sw/prism/pkg/net"
	"github.com/lucas-sw/prism/pkg/session"
)

const addr = "mem://test"

type pair struct {
	srv *session.Server
	cli *session.Peer
}

// newPair 用进程内传输建立一对连接。
func newPair(t *testing.T, reqs []uint32, build func(*session.Peer) map[uint32]session.HandlerFunc) pair {
	t.Helper()
	tr := pnet.NewInProcessTransport()
	matcher := session.NewTableMatcher(table(reqs))

	srv, err := session.Listen(tr, addr, pnet.LengthPrefixWirer{}, pframe.CmdPrefixFramer{}, matcher, build)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	cli, err := session.Dial(tr, addr, pnet.LengthPrefixWirer{}, pframe.CmdPrefixFramer{}, matcher, "dev-test", func(*session.Peer) map[uint32]session.HandlerFunc {
		return map[uint32]session.HandlerFunc{}
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() {
		_ = cli.Close()
		_ = srv.Shutdown(context.Background())
	})
	return pair{srv: srv, cli: cli}
}

// TestSingleInFlight 无 seq 命令：重复 Call 立即返回 ErrInFlight。
func TestSingleInFlight(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})

	p := newPair(t, []uint32{0x0C}, func(*session.Peer) map[uint32]session.HandlerFunc {
		return map[uint32]session.HandlerFunc{
			0x0C: func(_ context.Context, f session.Frame) ([]byte, error) {
				close(entered)
				<-release
				return f.Payload, nil
			},
		}
	})

	go func() {
		_, _ = p.cli.Call(context.Background(), 0x0C, []byte{1})
	}()
	<-entered

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := p.cli.Call(ctx, 0x0C, []byte{2})
	if !errors.Is(err, session.ErrInFlight) {
		t.Fatalf("second call err = %v, want ErrInFlight", err)
	}
	close(release)
}

// TestCmd16SingleInFlight 验证 cmd16 无 seq 槽位：同一命令只允许一个在途请求。
//
// 这是线格式的事实，不是缺陷：需要并发请使用 cmd32 / envelope。
func TestCmd16SingleInFlight(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})

	p := newPair(t, []uint32{0x0C}, func(*session.Peer) map[uint32]session.HandlerFunc {
		return map[uint32]session.HandlerFunc{
			0x0C: func(_ context.Context, f session.Frame) ([]byte, error) {
				close(entered)
				<-release
				return f.Payload, nil
			},
		}
	})

	go func() {
		<-entered
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if _, err := p.cli.Call(ctx, 0x0C, []byte{2}); !errors.Is(err, session.ErrInFlight) {
			t.Errorf("并发请求应返回 ErrInFlight，得到 %v", err)
		}
		close(release)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := p.cli.Call(ctx, 0x0C, []byte{1}); err != nil {
		t.Fatalf("首个请求应成功: %v", err)
	}
}

// TestRegistryBindAndTo 验证设备身份绑定与寻址。
func TestRegistryBindAndTo(t *testing.T) {
	p := newPair(t, []uint32{0x00}, func(*session.Peer) map[uint32]session.HandlerFunc {
		return map[uint32]session.HandlerFunc{0x00: func(context.Context, session.Frame) ([]byte, error) { return []byte{1}, nil }}
	})

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	peer, err := p.srv.WaitPeer(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if err := p.srv.Bind(peer, "DCPS-003"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	got, ok := p.srv.To("DCPS-003")
	if !ok || got != peer {
		t.Fatal("To(DCPS-003) did not return the bound peer")
	}
	if err := p.srv.Bind(peer, ""); !errors.Is(err, session.ErrReservedKey) {
		t.Fatalf("empty bind err = %v", err)
	}
}

// TestOrderedShutdown 有序关闭：停止接收 → 等待在途 → 关闭连接。
func TestOrderedShutdown(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})

	p := newPair(t, []uint32{0x0C}, func(*session.Peer) map[uint32]session.HandlerFunc {
		return map[uint32]session.HandlerFunc{
			0x0C: func(_ context.Context, f session.Frame) ([]byte, error) {
				close(entered)
				<-release
				return f.Payload, nil
			},
		}
	})

	go func() {
		_, _ = p.cli.Call(context.Background(), 0x0C, []byte{1})
	}()
	<-entered

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = p.srv.Shutdown(ctx)
		close(done)
	}()

	// Shutdown 必须在在途请求完成前阻塞
	select {
	case <-done:
		t.Fatal("shutdown returned before in-flight completed")
	case <-time.After(100 * time.Millisecond):
	}

	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown did not finish")
	}
}

// table 由请求号列表生成「请求 → 应答」表（应答号 = 请求号 ^ 0x80）。
func table(reqs []uint32) map[uint32]uint32 {
	m := make(map[uint32]uint32, len(reqs))
	for _, r := range reqs {
		m[r] = r ^ 0x80
	}
	return m
}
