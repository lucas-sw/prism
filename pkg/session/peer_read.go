package session

// 本文件是 Peer 的读循环、应答配对与入站处理。

import (
	"context"
	"errors"

	"github.com/lucas-sw/prism/pkg/wire"
)

func (p *Peer) readLoop() {
	for {
		r, err := p.fio.ReadScope()
		if err != nil {
			_ = p.Fail("eof", err)
			return
		}
		f, err := p.codec.ReadFrame(r)
		if err != nil {
			// 坏帧（CRC 不符等）只丢这一帧；IO 错误才关连接。
			if !errors.Is(err, wire.ErrBadFrame) {
				_ = p.Fail("eof", err)
				return
			}
			continue
		}

		p.Touch() // 任何合法入站帧都续约
		isResp := false
		if f.IsResp != nil {
			isResp = *f.IsResp
		} else {
			isResp = p.m.IsReply(f.Cmd)
		}

		if isResp {
			p.emit(Frame{Cmd: f.Cmd, Seq: f.Seq, IsResp: f.IsResp, ClientID: p.ClientID(), Payload: f.Payload, Meta: f.Meta})
			p.deliver(f.Cmd, f.Seq, f.Payload)
			continue
		}

		p.mu.Lock()
		if p.inboundStopped {
			p.mu.Unlock()
			continue
		}
		h := p.handlers[f.Cmd]
		if h != nil {
			p.beginWorkLocked()
		}
		p.mu.Unlock()
		if h != nil {
			go p.serve(Frame{
				Cmd: f.Cmd, Seq: f.Seq, IsResp: f.IsResp,
				ClientID: p.ClientID(), Payload: f.Payload, Meta: f.Meta,
			}, h)
		}
	}
}

// emit 通知帧观察者（nil 安全）。
func (p *Peer) emit(f Frame) {
	p.mu.Lock()
	obs := p.observer
	p.mu.Unlock()
	if obs != nil {
		obs(f)
	}
}

func (p *Peer) deliver(replyCmd uint32, seq string, payload []byte) {
	k := keyOf(replyCmd, seq)
	p.mu.Lock()
	ch := p.waiting[k]
	delete(p.waiting, k) // 无调用方时也释放配对键，丢弃迟到的应答
	p.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- payload:
	default:
	}
}

// ServeResult 是一次入站请求的处理结果（供观测/日志使用）。
type ServeResult struct {
	Cmd       uint32
	Seq       string
	ClientID  string
	Outcome   string // ok | biz_err | sys_err | unary
	ReplySent bool
	Err       string
}

// serve 处理一次入站请求，并区分三种回包语义。
//
//	(err == nil,  reply != nil) → 正常回包：outcome=ok,      reply_sent=true
//	(err != nil,  reply != nil) → 业务错误应答：outcome=biz_err, reply_sent=true
//	(err != nil,  reply == nil) → 系统错误：有 ErrorResponder 时回包，否则不回
//
// 单向通知（无应答路由）始终保持 reply_sent=false。
func (p *Peer) serve(f Frame, h HandlerFunc) {
	defer p.finishWork()

	replyCmd, hasReply := p.m.ReplyOf(f.Cmd)
	if !hasReply {
		// 单向通知：执行 handler 但永不回包。
		_, err := h(context.Background(), f)
		p.logServe(f, "unary", false, err)
		if errors.Is(err, ErrFatal) {
			_ = p.Close()
		}
		return
	}

	reply, err := h(context.Background(), f)

	switch {
	case err == nil && reply != nil:
		p.writeServeReply(replyCmd, f, reply)
		p.logServe(f, "ok", true, nil)
		return
	case err != nil && reply != nil:
		// 业务显式返回了带错误码的应答：照常回包。
		p.writeServeReply(replyCmd, f, reply)
		p.logServe(f, "biz_err", true, err)
		return
	}

	// err != nil && reply == nil
	if fn := p.errorResponder(); fn != nil {
		if cmd, resp := fn(context.Background(), f.Cmd, nil, err); resp != nil {
			if raw, encErr := p.encodeAny(cmd, resp); encErr == nil {
				p.writeServeReply(cmd, f, raw)
				p.logServe(f, "sys_err", true, err)
				// 致命错误：把拒绝原因写回去之后关闭连接。
				if errors.Is(err, ErrFatal) {
					_ = p.Close()
				}
				return
			}
		}
	}
	// 未配置钩子或钩子返回 nil：不写回任何字节。
	p.logServe(f, "sys_err", false, err)
	if errors.Is(err, ErrFatal) {
		_ = p.Close()
	}
}

// writeServeReply 把应答写回对端。
func (p *Peer) writeServeReply(cmd uint32, f Frame, raw []byte) {
	_ = p.writeReply(cmd, f, raw)
}
