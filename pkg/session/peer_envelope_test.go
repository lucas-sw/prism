package session_test

// 本文件验证信封编解码器真正接入了 Peer 的收发链路。
//
// 关键点：配置信封后，帧的头部布局由 HeaderCodec 决定，
// 应答配对改用 Header.ReqID；未配置时旧路径完全不变。

import (
	"context"
	"sync"
	"testing"
	"time"

	pframe "github.com/lucas-sw/prism/pkg/frame"
	pnet "github.com/lucas-sw/prism/pkg/net"
	"github.com/lucas-sw/prism/pkg/session"
)

// newEnvelopePair 建立一对启用信封的 Peer。
//
// 注意：Dial 返回后 readLoop 已启动，UseEnvelope 必须在 start 之前生效，
// 因此这里通过 build 回调在两端的 Peer 上设置。（build 在 start 之前执行）
func newEnvelopePair(t *testing.T, codec session.EnvelopeCodec, reqs []uint32,
	serverHandlers map[uint32]session.HandlerFunc) (*session.Server, *session.Peer) {
	t.Helper()

	tr := pnet.NewInProcessTransport()
	matcher := session.NewTableMatcher(table(reqs))

	srv, err := session.Listen(tr, addr, pnet.LengthPrefixWirer{}, pframe.CmdPrefixFramer{}, matcher,
		func(p *session.Peer) map[uint32]session.HandlerFunc {
			p.UseEnvelope(codec)
			return serverHandlers
		})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	cli, err := session.Dial(tr, addr, pnet.LengthPrefixWirer{}, pframe.CmdPrefixFramer{}, matcher, "dev-1",
		func(p *session.Peer) map[uint32]session.HandlerFunc {
			p.UseEnvelope(codec)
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

// TestEnvelopeCallAndReply 验证信封模式下的请求/应答往返。
func TestEnvelopeCallAndReply(t *testing.T) {
	codec := session.NewEnvelopePipeline(session.NewFlatHeaderCodec(0x80), nil)

	_, cli := newEnvelopePair(t, codec, []uint32{0x0C},
		map[uint32]session.HandlerFunc{
			0x0C: func(_ context.Context, f session.Frame) ([]byte, error) {
				return append([]byte("ans:"), f.Payload...), nil
			},
		})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	got, err := cli.Call(ctx, 0x0C, 7, []byte("hello"))
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if string(got) != "ans:hello" {
		t.Fatalf("应答不符: %q", got)
	}
}

// TestEnvelopeConcurrentCalls 验证并发 Call 按 ReqID 正确配对。
func TestEnvelopeConcurrentCalls(t *testing.T) {
	codec := session.NewEnvelopePipeline(session.NewFlatHeaderCodec(0x80), nil)

	_, cli := newEnvelopePair(t, codec, []uint32{0x0C},
		map[uint32]session.HandlerFunc{
			0x0C: func(_ context.Context, f session.Frame) ([]byte, error) {
				// 让先到的请求后回，制造乱序
				time.Sleep(time.Duration(f.Seq%3) * 10 * time.Millisecond)
				return f.Payload, nil
			},
		})

	const n = 5
	var wg sync.WaitGroup
	errs := make(chan error, n)

	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(seq int) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			payload := []byte{byte('a' + seq)}
			got, err := cli.Call(ctx, 0x0C, uint64(seq), payload)
			if err != nil {
				errs <- err
				return
			}
			if string(got) != string(payload) {
				errs <- errorsNew("响应错配: 期望 " + string(payload) + " 得到 " + string(got))
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// TestEnvelopeCallbackWakesWaiter 验证应答帧直接唤醒等待方、不进 Handler。
//
// 若响应误入业务 Handler，会因 handler 内部再次 Call 而死锁。
func TestEnvelopeCallbackWakesWaiter(t *testing.T) {
	codec := session.NewEnvelopePipeline(session.NewFlatHeaderCodec(0x80), nil)

	var handlerCalls int
	var mu sync.Mutex
	_, cli := newEnvelopePair(t, codec, []uint32{0x0C},
		map[uint32]session.HandlerFunc{
			0x0C: func(_ context.Context, f session.Frame) ([]byte, error) {
				mu.Lock()
				handlerCalls++
				mu.Unlock()
				return f.Payload, nil
			},
			// 应答号也注册 handler：若实现有误会走这里
			0x8C: func(_ context.Context, _ session.Frame) ([]byte, error) {
				t.Error("应答帧不应进入业务 Handler")
				return nil, nil
			},
		})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if _, err := cli.Call(ctx, 0x0C, 1, []byte("x")); err != nil {
		t.Fatalf("Call: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if handlerCalls != 1 {
		t.Fatalf("handler 应被调用 1 次，实际 %d", handlerCalls)
	}
}

// TestEnvelopeCallTimeout 验证超时不重试（handler 只被调用一次）。
func TestEnvelopeCallTimeout(t *testing.T) {
	codec := session.NewEnvelopePipeline(session.NewFlatHeaderCodec(0x80), nil)

	var calls int32
	var mu sync.Mutex
	_, cli := newEnvelopePair(t, codec, []uint32{0x0C},
		map[uint32]session.HandlerFunc{
			0x0C: func(_ context.Context, f session.Frame) ([]byte, error) {
				mu.Lock()
				calls++
				mu.Unlock()
				time.Sleep(200 * time.Millisecond) // 超过客户端超时
				return f.Payload, nil
			},
		})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	if _, err := cli.Call(ctx, 0x0C, 1, []byte("x")); err == nil {
		t.Fatal("应超时")
	}
	time.Sleep(300 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatalf("超时不应重试，handler 调用次数应为 1，实际 %d", calls)
	}
}

// TestEnvelopeOffKeepsLegacyWire 验证不启用信封时仍用旧格式。
func TestEnvelopeOffKeepsLegacyWire(t *testing.T) {
	// 不调用 UseEnvelope：走 CmdPrefixFramer + 首字节命令号
	p := newPair(t, []uint32{0x0C}, func(*session.Peer) map[uint32]session.HandlerFunc {
		return map[uint32]session.HandlerFunc{
			0x0C: func(_ context.Context, f session.Frame) ([]byte, error) {
				return f.Payload, nil
			},
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	got, err := p.cli.Call(ctx, 0x0C, 0, []byte("legacy"))
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if string(got) != "legacy" {
		t.Fatalf("应答不符: %q", got)
	}
}

// errorsNew 避免额外 import errors。
func errorsNew(s string) error { return &simpleErr{s} }

type simpleErr struct{ s string }

func (e *simpleErr) Error() string { return e.s }
