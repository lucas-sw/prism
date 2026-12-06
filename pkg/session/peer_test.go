package session_test

import (
	"context"
	"encoding/binary"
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
		_, _ = p.cli.Call(context.Background(), 0x0C, 0, []byte{1})
	}()
	<-entered

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := p.cli.Call(ctx, 0x0C, 0, []byte{2})
	if !errors.Is(err, session.ErrInFlight) {
		t.Fatalf("second call err = %v, want ErrInFlight", err)
	}
	close(release)
}

// TestPayloadSeqConcurrent 带 seq 命令：按 (应答号, seq) 并发配对。
func TestPayloadSeqConcurrent(t *testing.T) {
	p := newPair(t, []uint32{0xCC}, func(*session.Peer) map[uint32]session.HandlerFunc {
		return map[uint32]session.HandlerFunc{
			0xCC: func(_ context.Context, f session.Frame) ([]byte, error) {
				time.Sleep(20 * time.Millisecond)
				return f.Payload, nil // 回显 msgId
			},
		}
	})

	extract := func(b []byte) (uint64, bool) { return session.ScanVarintField(b, 1) }
	for _, cmd := range []uint32{0xCC, 0x4C} {
		p.cli.SetExtractor(cmd, extract)
	}

	const n = 4
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		seq := uint64(i + 1)
		go func() {
			req := msgID(seq)
			reply, err := p.cli.Call(context.Background(), 0xCC, seq, req)
			if err != nil {
				errs <- err
				return
			}
			got, ok := session.ScanVarintField(reply, 1)
			if !ok || got != seq {
				errs <- errors.New("seq mismatch")
				return
			}
			errs <- nil
		}()
	}
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent call: %v", err)
		}
	}
}

// msgID 手写 protobuf 编码：field 1, varint。
func msgID(v uint64) []byte {
	buf := make([]byte, 0, 11)
	buf = append(buf, 0x08)
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(tmp[:], v)
	return append(buf, tmp[:n]...)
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
		_, _ = p.cli.Call(context.Background(), 0x0C, 0, []byte{1})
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
