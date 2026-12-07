package session_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	pframe "github.com/lucas-sw/prism/pkg/frame"
	pnet "github.com/lucas-sw/prism/pkg/net"
	"github.com/lucas-sw/prism/pkg/session"
)

// servePair 是一条测试连接及其服务端处理结果通道。
type servePair struct {
	cli     *session.Peer
	results chan session.ServeResult
}

// newServePair 建立一对连接，并注入编码器、结果观察者与可选错误应答钩子。
//
// handler 的返回值约定与 assembly 一致：[]byte 已是编码后的载荷。
// cmd16 的帧头没有 seq 槽位，因此这些用例天然是「同命令单在途」。
func newServePair(t *testing.T, handler session.HandlerFunc, responder session.ErrorResponder) servePair {
	t.Helper()
	tr := pnet.NewInProcessTransport()
	matcher := session.NewTableMatcher(map[uint32]uint32{0x01: 0x81})
	results := make(chan session.ServeResult, 8)

	srv, err := session.Listen(tr, "mem://err", pnet.LengthPrefixWirer{}, pframe.CmdPrefixFramer{}, matcher, func(p *session.Peer) map[uint32]session.HandlerFunc {
		// 测试用编码器：消息就是字符串字节，无需 protobuf。
		p.SetReplyEncoder(func(_ uint32, msg any) ([]byte, error) {
			s, ok := msg.(string)
			if !ok {
				return nil, errors.New("not a string")
			}
			return []byte(s), nil
		})
		p.SetServeObserver(func(r session.ServeResult) { results <- r })
		if responder != nil {
			p.SetErrorResponder(responder)
		}
		return map[uint32]session.HandlerFunc{0x01: handler}
	})
	if err != nil {
		t.Fatal(err)
	}

	cli, err := session.Dial(tr, "mem://err", pnet.LengthPrefixWirer{}, pframe.CmdPrefixFramer{}, matcher, "dev",
		func(*session.Peer) map[uint32]session.HandlerFunc { return nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cli.Close()
		_ = srv.Shutdown(context.Background())
	})
	return servePair{cli: cli, results: results}
}

// wait 等待一条处理结果。
func (p servePair) wait(t *testing.T) session.ServeResult {
	t.Helper()
	select {
	case r := <-p.results:
		return r
	case <-time.After(2 * time.Second):
		t.Fatal("未收到处理结果")
		return session.ServeResult{}
	}
}

// TestServeNilErrNoResponder 验证 (nil, err) 且无钩子：不写回任何字节。
func TestServeNilErrNoResponder(t *testing.T) {
	p := newServePair(t, func(context.Context, session.Frame) ([]byte, error) {
		return nil, errors.New("boom")
	}, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	if _, err := p.cli.Call(ctx, 0x01, []byte("ping")); err == nil {
		t.Fatal("未回包时调用方应超时")
	}

	res := p.wait(t)
	if res.Outcome != "sys_err" {
		t.Fatalf("outcome = %q, 期望 sys_err", res.Outcome)
	}
	if res.ReplySent {
		t.Fatal("reply_sent 应为 false")
	}
	if res.Err != "boom" {
		t.Fatalf("err = %q, 期望 boom", res.Err)
	}
}

// TestServeRespWithErr 验证 (nonNilResp, err) 照常回包。
func TestServeRespWithErr(t *testing.T) {
	p := newServePair(t, func(context.Context, session.Frame) ([]byte, error) {
		return []byte("biz-error-frame"), errors.New("biz failed")
	}, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got, err := p.cli.Call(ctx, 0x01, []byte("ping"))
	if err != nil {
		t.Fatalf("带应答的业务错误不应超时: %v", err)
	}
	if string(got) != "biz-error-frame" {
		t.Fatalf("回包 = %q", got)
	}

	res := p.wait(t)
	if res.Outcome != "biz_err" {
		t.Fatalf("outcome = %q, 期望 biz_err", res.Outcome)
	}
	if !res.ReplySent {
		t.Fatal("reply_sent 应为 true")
	}
	if !strings.Contains(res.Err, "biz failed") {
		t.Fatalf("err = %q", res.Err)
	}
}

// TestServeErrorResponder 验证 (nil, err) 且有钩子：回错误帧。
func TestServeErrorResponder(t *testing.T) {
	p := newServePair(t, func(context.Context, session.Frame) ([]byte, error) {
		return nil, errors.New("boom")
	}, func(_ context.Context, reqCmd uint32, _ any, err error) (uint32, any) {
		return reqCmd ^ 0x80, "err:" + err.Error()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got, err := p.cli.Call(ctx, 0x01, []byte("ping"))
	if err != nil {
		t.Fatalf("钩子回包后不应超时: %v", err)
	}
	if string(got) != "err:boom" {
		t.Fatalf("错误帧 = %q", got)
	}

	res := p.wait(t)
	if res.Outcome != "sys_err" {
		t.Fatalf("outcome = %q, 期望 sys_err", res.Outcome)
	}
	if !res.ReplySent {
		t.Fatal("reply_sent 应为 true")
	}
}

// TestServeZeroByteReplyWithErr 验证「编码成功但零字节」的应答照样回包。
//
// 这是 bool-only 应答的失败态：proto3 把全默认值编码成 0 字节，
// 框架必须把「没有应答」与「应答是空载荷」区分开 —— 判据是 nil，不是长度。
func TestServeZeroByteReplyWithErr(t *testing.T) {
	p := newServePair(t, func(context.Context, session.Frame) ([]byte, error) {
		// 非 nil 的空切片：等价于 proto.Marshal(&Pong{Ok:false})。
		return []byte{}, errors.New("device offline")
	}, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got, err := p.cli.Call(ctx, 0x01, []byte("ping"))
	if err != nil {
		t.Fatalf("零字节应答不应超时: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("载荷应为空，得到 %x", got)
	}

	res := p.wait(t)
	if res.Outcome != "biz_err" {
		t.Fatalf("outcome = %q, 期望 biz_err", res.Outcome)
	}
	if !res.ReplySent {
		t.Fatal("零字节应答也必须 reply_sent=true")
	}
}
