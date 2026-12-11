package session

// 本文件是 Peer 的入站观测与应答编码注入。

// logServe 输出结构化日志（字段：outcome / reply_sent / err）。
func (p *Peer) logServe(f Frame, outcome string, replySent bool, err error) {
	p.mu.Lock()
	obs := p.serveObserver
	p.mu.Unlock()
	if obs == nil {
		return
	}
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	obs(ServeResult{
		Cmd: f.Cmd, Seq: f.Seq, ClientID: p.ClientID(),
		Outcome: outcome, ReplySent: replySent, Err: msg,
	})
}

// SetServeObserver 注册入站处理结果回调（nil 表示关闭）。
func (p *Peer) SetServeObserver(fn func(ServeResult)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.serveObserver = fn
}

// SetReplyEncoder 注入应答编码器（由生成代码提供，避免本层 import protobuf）。
func (p *Peer) SetReplyEncoder(fn ReplyEncoder) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.encoder = fn
}

// encodeAny 用注入的编码器编码任意消息。
func (p *Peer) encodeAny(cmd uint32, msg any) ([]byte, error) {
	p.mu.Lock()
	enc := p.encoder
	p.mu.Unlock()
	if enc == nil {
		return nil, ErrUnsupportedFraming
	}
	return enc(cmd, msg)
}
