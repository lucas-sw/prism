package session

// 本文件是 Peer 的出站写帧、Send 与 Call。

import (
	"context"
	"strconv"

	"github.com/lucas-sw/prism/pkg/wire"
)

// write 发送一帧（不带应答语义）。
func (p *Peer) write(cmd uint32, seq string, payload []byte) error {
	return p.writeFrame(wire.Frame{Cmd: cmd, Seq: seq, Payload: payload})
}

// writeReply 以入站请求为模板构造应答帧。
//
// 关联号沿用请求的、Meta 原样交回（终端地址、状态码这类协议头字段
// 由 L2 自己解释），方向标志显式置为应答。
func (p *Peer) writeReply(cmd uint32, req Frame, payload []byte) error {
	isResp := true
	return p.writeFrame(wire.Frame{
		Cmd: cmd, Seq: req.Seq, IsResp: &isResp, Meta: req.Meta, Payload: payload,
	})
}

// writeFrame 是唯一的出站入口：写作用域与刷出由 L1 负责，
// 帧布局与加密由 L2 负责，本层只填 Frame。
func (p *Peer) writeFrame(f wire.Frame) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	w, done := p.fio.WriteScope()
	if err := p.codec.WriteFrame(w, f); err != nil {
		_ = p.Fail("write", err)
		return err
	}
	if err := done(); err != nil {
		_ = p.Fail("write", err)
		return err
	}
	return nil
}

// Send 发送单向消息；连接不在线时返回 ErrOffline。
//
// 单向消息没有应答，因此不分配关联号。
func (p *Peer) Send(cmd uint32, payload []byte) error {
	// 单向发送只要求该命令被声明过（有应答或无应答均可）。
	if !p.m.IsReply(cmd) {
		if c, ok := p.m.(interface{ IsRequest(uint32) bool }); ok && !c.IsRequest(cmd) {
			return ErrNoReply
		}
	}
	select {
	case <-p.done:
		return ErrOffline
	default:
	}
	// 单向消息不分配关联号。
	return p.write(cmd, "", payload)
}

// Call 发送请求并等待应答载荷。
//
// 关联号由本连接分配（调用方不可见）：
//   - 线格式有 seq 槽位（cmd32）时为每个请求分配唯一值，可并发；
//   - 没有槽位（cmd16）时恒为 0，同一命令单在途，重复 Call 返回 ErrInFlight。
func (p *Peer) Call(ctx context.Context, cmd uint32, payload []byte) ([]byte, error) {
	replyCmd, ok := p.m.ReplyOf(cmd)
	if !ok {
		return nil, ErrNoReply
	}
	var seq string
	if p.carriesSeq() {
		seq = strconv.FormatUint(p.nextSeq(), 10)
	}
	k := keyOf(replyCmd, seq)

	ch := make(chan []byte, 1)

	p.mu.Lock()
	if _, dup := p.waiting[k]; dup {
		p.mu.Unlock()
		return nil, ErrInFlight
	}
	p.waiting[k] = ch
	p.mu.Unlock()

	p.inflight.Add(1)
	defer p.inflight.Done()

	defer func() {
		p.mu.Lock()
		delete(p.waiting, k)
		p.mu.Unlock()
	}()

	if err := p.write(cmd, seq, payload); err != nil {
		return nil, err
	}

	select {
	case b := <-ch:
		return b, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.done:
		return nil, ErrOffline
	}
}
