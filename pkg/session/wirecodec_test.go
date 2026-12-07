package session_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"
	"time"

	pframe "github.com/lucas-sw/prism/pkg/frame"
	pnet "github.com/lucas-sw/prism/pkg/net"
	"github.com/lucas-sw/prism/pkg/session"
)

// cmd32Pair 用 cmd32（4B 长度前缀 + 2B cmd + 4B seq）建立一对连接。
func cmd32Pair(t *testing.T, pairs map[uint32]uint32, build func(*session.Peer) map[uint32]session.HandlerFunc) (*session.Server, *session.Peer) {
	t.Helper()
	tr := pnet.NewInProcessTransport()
	matcher := session.NewTableMatcher(pairs)

	srv, err := session.Listen(tr, "mem://cmd32", pnet.LengthPrefix32Wirer{}, pframe.FixedHeaderFramer{}, matcher, build)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	cli, err := session.Dial(tr, "mem://cmd32", pnet.LengthPrefix32Wirer{}, pframe.FixedHeaderFramer{}, matcher, "dev-32", func(*session.Peer) map[uint32]session.HandlerFunc {
		return map[uint32]session.HandlerFunc{}
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() {
		_ = cli.Close()
		_ = srv.Shutdown(context.Background())
	})
	return srv, cli
}

// TestCmd32CodecRoundTrip 直接验证 WireCodec 的编解码对称性。
func TestCmd32CodecRoundTrip(t *testing.T) {
	c := session.FixedHeaderCodec{}
	payload := []byte{0xDE, 0xAD, 0xBE, 0xEF}

	body, err := c.Encode(0x0102, 0x11223344, payload)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if len(body) != pframe.Cmd32HeadLen+len(payload) {
		t.Fatalf("body len = %d", len(body))
	}
	// 头部字节必须是大端 [cmd2][seq4]。
	if got := body[0:2]; !bytes.Equal(got, []byte{0x01, 0x02}) {
		t.Fatalf("cmd bytes = %x", got)
	}
	if got := body[2:6]; !bytes.Equal(got, []byte{0x11, 0x22, 0x33, 0x44}) {
		t.Fatalf("seq bytes = %x", got)
	}

	cmd, seq, got, err := c.Decode(body)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if cmd != 0x0102 || seq != 0x11223344 {
		t.Fatalf("cmd=0x%04X seq=0x%08X", cmd, seq)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("payload = %x, want %x", got, payload)
	}
}

// TestCmd32OutboundWritesSeq 验证出站封包把会话层分配的 seq 写进头部。
//
// seq 由连接分配（调用方不可见），因此断言「非零且两端一致」而非某个固定值。
func TestCmd32OutboundWritesSeq(t *testing.T) {
	got := make(chan session.Frame, 1)

	_, cli := cmd32Pair(t, map[uint32]uint32{0x10: 0x90}, func(*session.Peer) map[uint32]session.HandlerFunc {
		return map[uint32]session.HandlerFunc{
			0x10: func(_ context.Context, f session.Frame) ([]byte, error) {
				got <- f
				return f.Payload, nil
			},
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := cli.Call(ctx, 0x10, []byte{0xAA, 0xBB}); err != nil {
		t.Fatalf("call: %v", err)
	}

	select {
	case f := <-got:
		if f.Cmd != 0x10 {
			t.Fatalf("cmd = 0x%02X", f.Cmd)
		}
		if f.Seq == 0 {
			t.Fatal("出站未把 seq 写进头部（seq = 0）")
		}
		if !bytes.Equal(f.Payload, []byte{0xAA, 0xBB}) {
			t.Fatalf("payload = %x", f.Payload)
		}
	case <-ctx.Done():
		t.Fatal("服务端未收到请求")
	}
}

// TestCmd32ConcurrentByHeaderSeq 验证 cmd32 的并发配对靠头部 seq（调用方不传 seq）。
func TestCmd32ConcurrentByHeaderSeq(t *testing.T) {
	release := make(chan struct{})
	_, cli := cmd32Pair(t, map[uint32]uint32{0x11: 0x91}, func(*session.Peer) map[uint32]session.HandlerFunc {
		return map[uint32]session.HandlerFunc{
			0x11: func(_ context.Context, f session.Frame) ([]byte, error) {
				// 把 seq 回显进应答：调用方据此校验「拿到的是自己那条」。
				<-release
				out := make([]byte, 4)
				binary.BigEndian.PutUint32(out, uint32(f.Seq))
				return out, nil
			},
		}
	})

	const n = 5
	errs := make(chan error, n)
	seen := make(chan uint32, n)
	for i := 0; i < n; i++ {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			b, err := cli.Call(ctx, 0x11, nil)
			if err != nil {
				errs <- err
				return
			}
			if len(b) != 4 {
				errs <- errors.New("short reply")
				return
			}
			seen <- binary.BigEndian.Uint32(b)
			errs <- nil
		}()
	}

	// 让全部请求先注册在途，再统一放行：验证同一时刻多个在途请求互不干扰。
	time.Sleep(100 * time.Millisecond)
	close(release)

	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent call: %v", err)
		}
	}
	close(seen)
	uniq := map[uint32]bool{}
	for v := range seen {
		if v == 0 {
			t.Fatal("应答的 seq 不应为 0")
		}
		if uniq[v] {
			t.Fatalf("seq 重复: %d", v)
		}
		uniq[v] = true
	}
}

// TestCmd16SequentialCalls 验证 cmd16 没有 seq 槽位，但串行请求-应答正常工作。
func TestCmd16SequentialCalls(t *testing.T) {
	p := newPair(t, []uint32{0x0C}, func(*session.Peer) map[uint32]session.HandlerFunc {
		return map[uint32]session.HandlerFunc{
			0x0C: func(_ context.Context, f session.Frame) ([]byte, error) {
				return f.Payload, nil
			},
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	reply, err := p.cli.Call(ctx, 0x0C, []byte{0x01})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if !bytes.Equal(reply, []byte{0x01}) {
		t.Fatalf("reply = %x", reply)
	}
}
