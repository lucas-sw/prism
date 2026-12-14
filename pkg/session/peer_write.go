package session

// 本文件是 Peer 的出站写帧、Send 与 Call。

import (
	"context"
	"strconv"
	"time"

	"github.com/lucas-sw/prism/pkg/wire"
)

// write 串行写帧。排队取消只撤销当前请求，写到一半失败则由 writeFrame 关闭连接。
func (p *Peer) write(ctx context.Context, f wire.Frame) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.done:
		return ErrOffline
	case p.writing <- struct{}{}:
	}

	// 取得写权限时取消或断开可能也已就绪，必须在写第一字节前复查。
	var err error
	switch {
	case ctx.Err() != nil:
		err = ctx.Err()
	case p.checkOpen() != nil:
		err = ErrOffline
	case ctx.Done() == nil:
		err = p.writeFrame(f)
	default:
		stop := context.AfterFunc(ctx, p.interruptWrite)
		err = p.writeFrame(f)
		if !stop() {
			// 取消与整帧写完可能同时发生。等中断操作结束，避免误伤下一帧。
			<-p.writeInterrupted
			if err != nil {
				err = ctx.Err()
			} else if resetErr := p.conn.SetWriteDeadline(time.Time{}); resetErr != nil {
				_ = p.Fail("write", resetErr)
			}
		}
	}
	<-p.writing
	return err
}

func (p *Peer) interruptWrite() {
	if err := p.conn.SetWriteDeadline(time.Now()); err != nil {
		_ = p.Fail("write", err)
	}
	p.writeInterrupted <- struct{}{}
}

// writeReply 以入站请求为模板构造应答帧。
//
// 关联号沿用请求的、Meta 原样交回（终端地址、状态码这类协议头字段
// 由 L2 自己解释），方向标志显式置为应答。
func (p *Peer) writeReply(cmd uint32, req Frame, payload []byte) error {
	isResp := true
	return p.write(context.Background(), wire.Frame{
		Cmd: cmd, Seq: req.Seq, IsResp: &isResp, Meta: req.Meta, Payload: payload,
	})
}

// writeFrame 在持有写权限时调用。写作用域与刷出由 L1 负责，
// 帧布局与加密由 L2 负责，本层只填 Frame。
func (p *Peer) writeFrame(f wire.Frame) error {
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
// 对有应答的命令只发送不等待。无关联号时，该应答到达前保留配对键并丢弃应答。
func (p *Peer) Send(cmd uint32, payload []byte) error {
	// 单向发送只要求该命令被声明过（有应答或无应答均可）。
	if !p.m.IsReply(cmd) {
		if c, ok := p.m.(interface{ IsRequest(uint32) bool }); ok && !c.IsRequest(cmd) {
			return ErrNoReply
		}
	}
	replyCmd, hasReply := p.m.ReplyOf(cmd)
	p.mu.Lock()
	if err := p.checkOpen(); err != nil {
		p.mu.Unlock()
		return err
	}
	if hasReply && !p.carriesSeq() {
		if err := p.putWaiterLocked(keyOf(replyCmd, ""), nil); err != nil {
			p.mu.Unlock()
			return err
		}
	}
	p.mu.Unlock()
	// 单向消息不分配关联号。
	return p.write(context.Background(), wire.Frame{Cmd: cmd, Payload: payload})
}

// Call 发送请求并等待应答载荷。
//
// 关联号由本连接分配（调用方不可见）：
//   - 线格式有 seq 槽位（cmd32）时为每个请求分配唯一值，可并发；
//   - 没有槽位（cmd16）时关联号为空，同一应答命令单在途。
//     请求发出后超时或取消，同一配对键暂时返回 ErrReplyPending，直到旧应答被丢弃。
func (p *Peer) Call(ctx context.Context, cmd uint32, payload []byte) ([]byte, error) {
	return p.CallWithPrepare(ctx, cmd, payload, nil)
}

// CallWithPrepare 与 Call 相同，但在写入请求之前把本次关联号交给 prepare。
//
// 观测层可以用它把 note 之类的旁路元数据绑定到 (命令号, seq)，等应答帧
// 回来时再精确取回；prepare 必须快速返回、不得阻塞或 panic。
func (p *Peer) CallWithPrepare(ctx context.Context, cmd uint32, payload []byte, prepare func(seq string)) ([]byte, error) {
	replyCmd, ok := p.m.ReplyOf(cmd)
	if !ok {
		return nil, ErrNoReply
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var seq string
	if p.carriesSeq() {
		seq = strconv.FormatUint(p.nextSeq(), 10)
	}
	k := keyOf(replyCmd, seq)

	ch := make(chan []byte, 1)

	p.mu.Lock()
	if err := p.checkOpen(); err != nil {
		p.mu.Unlock()
		return nil, err
	}
	if err := p.putWaiterLocked(k, ch); err != nil {
		p.mu.Unlock()
		return nil, err
	}
	p.beginWorkLocked()
	p.mu.Unlock()

	defer p.finishWork()
	defer p.finishCall(k, ch, false)

	if prepare != nil {
		prepare(seq)
	}
	if err := p.write(ctx, wire.Frame{Cmd: cmd, Seq: seq, Payload: payload}); err != nil {
		return nil, err
	}

	select {
	case b := <-ch:
		return b, nil
	case <-ctx.Done():
		if seq == "" {
			p.finishCall(k, ch, true)
		}
		return nil, ctx.Err()
	case <-p.done:
		// 对端可能先回失败应答再断开。当两者已就绪时保留应答。
		select {
		case b := <-ch:
			return b, nil
		default:
			return nil, ErrOffline
		}
	}
}

func (p *Peer) checkOpen() error {
	select {
	case <-p.done:
		return ErrOffline
	default:
		return nil
	}
}

func (p *Peer) putWaiterLocked(k waitKey, ch chan []byte) error {
	if current, exists := p.waiting[k]; exists {
		if current == nil {
			return ErrReplyPending
		}
		return ErrInFlight
	}
	p.waiting[k] = ch
	return nil
}

func (p *Peer) finishCall(k waitKey, ch chan []byte, keepKey bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	// deliver 可能已经移除了旧项，下一个无序号请求可能占用了相同的键。
	if p.waiting[k] != ch {
		return
	}
	if keepKey {
		p.waiting[k] = nil
	} else {
		delete(p.waiting, k)
	}
}
