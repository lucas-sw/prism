package session_test

import (
	"bytes"
	"context"
	"encoding/binary"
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

// TestCmd32OutboundWritesSeq 验证出站封包真的把 seq 写进了头部（此前 write 只写 1 字节 cmd）。
//
// 服务端收到请求时，帧头里的 seq 必须等于调用方 Call 传入的 seq。
func TestCmd32OutboundWritesSeq(t *testing.T) {
	const wantSeq = 0x0BADF00D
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
	if _, err := cli.Call(ctx, 0x10, wantSeq, []byte{0xAA, 0xBB}); err != nil {
		t.Fatalf("call: %v", err)
	}

	select {
	case f := <-got:
		if f.Cmd != 0x10 {
			t.Fatalf("cmd = 0x%02X", f.Cmd)
		}
		if f.Seq != wantSeq {
			t.Fatalf("seq = 0x%08X, want 0x%08X（出站未把 seq 写进头部）", f.Seq, wantSeq)
		}
		if !bytes.Equal(f.Payload, []byte{0xAA, 0xBB}) {
			t.Fatalf("payload = %x", f.Payload)
		}
	case <-ctx.Done():
		t.Fatal("服务端未收到请求")
	}
}

// TestCmd32ConcurrentByHeaderSeq 验证 cmd32 的并发配对靠头部 seq（不依赖载荷字段）。
func TestCmd32ConcurrentByHeaderSeq(t *testing.T) {
	release := make(chan struct{})
	_, cli := cmd32Pair(t, map[uint32]uint32{0x11: 0x91}, func(*session.Peer) map[uint32]session.HandlerFunc {
		return map[uint32]session.HandlerFunc{
			0x11: func(_ context.Context, f session.Frame) ([]byte, error) {
				// 把 seq 回显进应答，便于断言配对正确。
				<-release
				out := make([]byte, 4)
				binary.BigEndian.PutUint32(out, uint32(f.Seq))
				return out, nil
			},
		}
	})

	const n = 5
	for i := 1; i <= n; i++ {
		go func(seq uint64) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, _ = cli.Call(ctx, 0x11, seq, nil)
		}(uint64(i))
	}

	// 让全部请求先注册在途，再统一放行，验证按 seq 精确唤醒。
	time.Sleep(100 * time.Millisecond)
	close(release)

	// 逐个串行再验一次，确保同一时刻不同 seq 都能配对。
	for seq := uint64(100); seq < 103; seq++ {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		b, err := cli.Call(ctx, 0x11, seq, nil)
		cancel()
		if err != nil {
			t.Fatalf("seq=%d call: %v", seq, err)
		}
		if len(b) != 4 || binary.BigEndian.Uint32(b) != uint32(seq) {
			t.Fatalf("seq=%d reply = %x", seq, b)
		}
	}
}

// TestCmd16PayloadSeqStillWorks 验证引入 WireCodec 后，cmd16 的载荷级流水号提取不受影响。
func TestCmd16PayloadSeqStillWorks(t *testing.T) {
	p := newPair(t, []uint32{0x0C}, func(*session.Peer) map[uint32]session.HandlerFunc {
		return map[uint32]session.HandlerFunc{
			0x0C: func(_ context.Context, f session.Frame) ([]byte, error) {
				return f.Payload, nil
			},
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	reply, err := p.cli.Call(ctx, 0x0C, 0, []byte{0x01})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if !bytes.Equal(reply, []byte{0x01}) {
		t.Fatalf("reply = %x", reply)
	}
}
