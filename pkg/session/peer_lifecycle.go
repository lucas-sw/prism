package session

// 本文件是 Peer 的生命周期、错误与空闲计时。

import (
	"context"
	"time"
)

// Done 在连接关闭后关闭。
func (p *Peer) Done() <-chan struct{} { return p.done }

// Touch 记录一次入站活动（readLoop 每读到一帧调用）。
func (p *Peer) Touch() { p.lastSeen.Store(time.Now().UnixNano()) }

// Idle 返回距最近一次入站活动的时长；从未活动时返回 0。
func (p *Peer) Idle() time.Duration {
	ns := p.lastSeen.Load()
	if ns == 0 {
		return 0
	}
	return time.Since(time.Unix(0, ns))
}

// CloseWithReason 关闭连接并记录原因（eof / lease / kick / shutdown）。
func (p *Peer) CloseWithReason(reason string) error {
	p.reason.Store(reason)
	return p.Close()
}

// setReasonIfEmpty 只在尚未记录原因时写入（主动关闭的原因优先）。
func (p *Peer) setReasonIfEmpty(reason string) {
	if p.reason.Load() == nil {
		p.reason.Store(reason)
	}
}

// Fail 记录首个错误并关闭连接；读/写/租约/主动作废都走这里。
//
// 与标准库（net/http persistConn.close）一致：任何 I/O 错误都终结连接，
// 只保留第一次原因，重复调用安全。
func (p *Peer) Fail(reason string, err error) error {
	p.mu.Lock()
	if p.reason.Load() == nil {
		p.reason.Store(reason)
	}
	if p.closeErr == nil && err != nil {
		p.closeErr = err
	}
	p.mu.Unlock()
	return p.Close()
}

// Err 返回首个 I/O 错误；正常关闭时为 nil。
func (p *Peer) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closeErr
}

// Reason 返回关闭原因；未关闭时为空串。
func (p *Peer) Reason() string {
	if v := p.reason.Load(); v != nil {
		return v.(string)
	}
	return ""
}

// Device 返回连接持有的设备身份（服务端由 Bind 写入，客户端由 Dial 注入）。
func (p *Peer) ClientID() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.key
}

func (p *Peer) setClientID(k string) {
	p.mu.Lock()
	p.key = k
	p.mu.Unlock()
}

// SetObserver 注册入站应答帧观测回调（仅应答触发，避免与请求管线重复）。
func (p *Peer) SetObserver(fn func(Frame)) {
	p.mu.Lock()
	p.observer = fn
	p.mu.Unlock()
}

// carriesSeq 报告本连接能否并发多路复用。
//
// 只有线格式在线上有 seq 槽位时才为真（如 cmd32 的帧头）。
// cmd16 没有槽位，同一命令一次只允许一个在途请求。
func (p *Peer) carriesSeq() bool {
	if c, ok := p.codec.(interface{ CarriesSeq() bool }); ok {
		return c.CarriesSeq()
	}
	return false
}

// nextSeq 分配一个关联号（仅在线格式支持时使用）。
func (p *Peer) nextSeq() uint64 { return p.seqNo.Add(1) }

// Close 关闭连接。
func (p *Peer) Close() error {
	var err error
	p.closed.Do(func() {
		p.mu.Lock()
		p.inboundStopped = true
		close(p.done)
		p.mu.Unlock()
		err = p.conn.Close()
		if p.onClose != nil {
			p.onClose()
		}
	})
	return err
}

// StopInbound 拒绝新的入站请求，仍处理应答并允许主动发送，供有序关闭使用。
func (p *Peer) StopInbound() {
	p.mu.Lock()
	p.inboundStopped = true
	p.mu.Unlock()
}

// beginWorkLocked 在持有 mu 时登记一项新工作。
func (p *Peer) beginWorkLocked() {
	if p.inflight == 0 {
		p.idle = make(chan struct{})
	}
	p.inflight++
}

func (p *Peer) finishWork() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.inflight--
	if p.inflight == 0 {
		close(p.idle)
	}
}

// Drain 等待当前工作全部结束。不禁止后续请求，关闭钩子仍可使用连接。
func (p *Peer) Drain(ctx context.Context) error {
	p.mu.Lock()
	if p.inflight == 0 {
		p.mu.Unlock()
		return nil
	}
	idle := p.idle
	p.mu.Unlock()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
