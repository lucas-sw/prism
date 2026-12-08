package session

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	stdnet "net"

	pframe "github.com/lucas-sw/prism/pkg/frame"
	pnet "github.com/lucas-sw/prism/pkg/net"
)

var (
	// ErrOffline 表示对端不在线：连接已断开或从未建立。
	ErrOffline = errors.New("prism/session: peer offline")
	// ErrInFlight 表示同一配对键已有在途请求；本层不排队，立即拒绝。
	ErrInFlight = errors.New("prism/session: duplicate in-flight request")
	// ErrNoReply 表示该命令没有声明的应答。
	ErrNoReply = errors.New("prism/session: command has no reply")
	// ErrCmdOutOfRange 表示命令号超出该线格式的头部宽度（如 cmd16 的 1 字节）。
	ErrCmdOutOfRange = errors.New("prism/session: command number out of range")
	// ErrUnsupportedFraming 表示该 Framer 没有配套的 WireCodec。
	ErrUnsupportedFraming = errors.New("prism/session: unsupported framing")
)

// Frame 是 L3 交给 L4 的入站帧：命令号、流水号、设备身份与载荷一次性透传。
type Frame struct {
	Cmd      uint32
	Seq      uint64
	ClientID string
	Payload  []byte
	// Envelope 是信封模式下的原始信封（不透明）；非信封模式为 nil。
	//
	// 供 writeReply 原样交回 codec，使生成的 BuildReply 能自行交换
	// 终端地址、回填状态码等业务字段——会话层不解释其内容。
	Envelope *Envelope
}

// HandlerFunc 是入站处理函数。返回 (nil, err) 表示不回包。
type HandlerFunc func(ctx context.Context, f Frame) (reply []byte, err error)

type waitKey struct {
	cmd uint32
	seq uint64
	// sid 是字符串关联号（ReqIDStr），非空时优先于 seq。
	sid string
}

// keyOf 由命令号与关联号构造配对键。
func keyOf(cmd uint32, seq uint64, sid string) waitKey {
	if sid != "" {
		return waitKey{cmd: cmd, sid: sid}
	}
	return waitKey{cmd: cmd, seq: seq}
}

// Peer 是一条已建立的连接。
type Peer struct {
	conn stdnet.Conn
	w    pnet.Wirer
	f    pframe.Framer
	// wire 是与 f 配套的定长头编解码：入站拆包与出站封包共用一个实现。
	// nil 表示未提供（仅信封模式或测试用裸 Peer）。
	wire WireCodec
	m    Matcher

	writeMu sync.Mutex

	mu       sync.Mutex
	observer func(Frame)
	// errResponder 是可选错误应答钩子（默认 nil）。
	errResponder ErrorResponder
	// serveObserver 是入站处理结果回调（默认 nil）。
	serveObserver func(ServeResult)
	// encoder 是应答编码器，由装配层注入。
	encoder  ReplyEncoder
	waiting  map[waitKey]chan []byte
	handlers map[uint32]HandlerFunc
	key      string

	inflight sync.WaitGroup
	done     chan struct{}
	closed   sync.Once
	// onClose 在连接真正关闭后同步执行一次（服务端用它把 Peer 从注册表摘掉）。
	onClose func()

	// envelope 非 nil 时改走信封收发：由 HeaderCodec 决定头部布局，
	// 用 Header.ReqID 代替 Seq 做应答配对。
	// 为 nil 时保持既有 Frame/Cmd/Seq 路径不变。
	envelope EnvelopeCodec

	// seqNo 是本连接的关联号分配器：seq 由会话层分配，业务不可见。
	seqNo atomic.Uint64
}

// UseEnvelope 让本 Peer 改走信封收发。
//
// 必须在 start 之前调用；传 nil 表示恢复既有路径。
// 信封模式下，头部布局与关联号（ReqID）都由 codec 决定。
func (p *Peer) UseEnvelope(c EnvelopeCodec) {
	p.envelope = c
}

func newPeer(conn stdnet.Conn, w pnet.Wirer, f pframe.Framer, m Matcher) *Peer {
	var wire WireCodec
	if wc, err := WireCodecFor(f); err == nil {
		wire = wc
	}
	return &Peer{
		conn:    conn,
		w:       w,
		f:       f,
		wire:    wire,
		m:       m,
		waiting: make(map[waitKey]chan []byte),
		done:    make(chan struct{}),
	}
}

func (p *Peer) start(handlers map[uint32]HandlerFunc) {
	p.handlers = handlers
	go p.readLoop()
}

// Done 在连接关闭后关闭。
func (p *Peer) Done() <-chan struct{} { return p.done }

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
// 只有线格式在线上有 seq 槽位时才为真：cmd32（帧头）与 envelope（信封）。
// cmd16 没有槽位，同一命令一次只允许一个在途请求。
func (p *Peer) carriesSeq() bool {
	if p.envelope != nil {
		return true
	}
	return p.wire != nil && p.wire.CarriesSeq()
}

// nextSeq 分配一个关联号（仅在线格式支持时使用）。
func (p *Peer) nextSeq() uint64 { return p.seqNo.Add(1) }

// Close 关闭连接。
func (p *Peer) Close() error {
	var err error
	p.closed.Do(func() {
		close(p.done)
		err = p.conn.Close()
		if p.onClose != nil {
			p.onClose()
		}
	})
	return err
}

// Drain 等待在途处理与在途请求结束（带超时）。
func (p *Peer) Drain(ctx context.Context) error {
	ch := make(chan struct{})
	go func() {
		p.inflight.Wait()
		close(ch)
	}()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *Peer) readLoop() {
	for {
		body, err := p.w.Split(p.conn)
		if err != nil {
			_ = p.Close()
			return
		}
		// 信封模式：整帧交给 codec 解析头与关联号。
		if p.envelope != nil {
			if p.readEnvelope(body) {
				continue
			}
			return
		}

		// 关联号只来自线格式：cmd32 在帧头，cmd16 没有槽位（恒为 0）。
		// 会话层不解析业务载荷，因此不做任何载荷级提取。
		headCmd, headSeq, payload, err := p.locate(body)
		if err != nil {
			continue
		}
		cmd := headCmd
		seq := uint64(headSeq)
		if p.m.IsReply(cmd) {
			p.mu.Lock()
			obs := p.observer
			p.mu.Unlock()
			if obs != nil {
				obs(Frame{Cmd: cmd, Seq: seq, ClientID: p.ClientID(), Payload: payload})
			}
			p.deliver(cmd, seq, "", payload)
			continue
		}

		p.mu.Lock()
		h := p.handlers[cmd]
		p.mu.Unlock()
		if h != nil {
			p.inflight.Add(1)
			go p.serve(Frame{Cmd: cmd, Seq: seq, ClientID: p.ClientID(), Payload: payload}, h)
		}
	}
}

// locate 把帧体拆成 (cmd, seq, payload)。
//
// 有 WireCodec 时由它解析（与出站 Encode 完全对称）；
// 否则回退到 Framer，seq 由 Framer 给出（不含槽位时为 0）。
func (p *Peer) locate(body []byte) (uint32, uint32, []byte, error) {
	if p.wire != nil {
		return p.wire.Decode(body)
	}
	cmd, seq, start, err := p.f.Locate(body)
	if err != nil {
		return 0, 0, nil, err
	}
	if start < 0 || start > len(body) {
		return 0, 0, nil, ErrUnsupportedFraming
	}
	return cmd, seq, body[start:], nil
}

func (p *Peer) deliver(replyCmd uint32, seq uint64, sid string, payload []byte) {
	k := keyOf(replyCmd, seq, sid)
	p.mu.Lock()
	ch := p.waiting[k]
	// 关联号为 0（单向通知或信封未带 seq）时回落按命令号单在途匹配，
	// 信封与非信封模式行为必须一致，否则应答永远无法唤醒等待方。
	if ch == nil && sid == "" {
		// 无关联号的命令：按命令号单在途匹配。
		ch = p.waiting[keyOf(replyCmd, 0, "")]
		k = keyOf(replyCmd, 0, "")
	}
	if ch != nil {
		delete(p.waiting, k)
	}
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
	Seq       uint64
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
	defer p.inflight.Done()

	replyCmd, hasReply := p.m.ReplyOf(f.Cmd)
	if !hasReply {
		// 单向通知：执行 handler 但永不回包。
		_, err := h(context.Background(), f)
		p.logServe(f, "unary", false, err)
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
				return
			}
		}
	}
	// 未配置钩子或钩子返回 nil：不写回任何字节。
	p.logServe(f, "sys_err", false, err)
}

// writeServeReply 把应答写回对端。
func (p *Peer) writeServeReply(cmd uint32, f Frame, raw []byte) {
	_ = p.writeReply(cmd, f.Seq, f.Envelope, raw)
}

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

// write 发送一帧。// write 发送一帧。
//
// 信封模式由 codec 决定头部布局，seq 作为 ReqID 写入；
// 否则沿用既有 [cmd, payload] 格式。
func (p *Peer) write(cmd uint32, seq uint64, sid string, payload []byte) error {
	var body []byte
	if p.envelope != nil {
		env := Envelope{Cmd: cmd, ReqID: uint32(seq), ReqIDStr: sid, Body: EnvelopeBody{Raw: payload}}
		// 应答帧由 serve 单独构造，这里只发请求/单向消息。
		raw, err := p.envelope.Encode(env)
		if err != nil {
			return err
		}
		body = raw
	} else if p.wire != nil {
		// 与入站 locate 对称：cmd 与 seq 都写进头部（cmd32 携带 4 字节 seq）。
		raw, err := p.wire.Encode(cmd, uint32(seq), payload)
		if err != nil {
			return err
		}
		body = raw
	} else {
		body = make([]byte, 1+len(payload))
		body[0] = byte(cmd)
		copy(body[1:], payload)
	}

	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return p.w.Wrap(p.conn, body)
}

// writeReply 发送应答帧（信封模式下标记 IsResp）。
func (p *Peer) writeReply(cmd uint32, seq uint64, req *Envelope, payload []byte) error {
	if p.envelope == nil {
		return p.write(cmd, seq, "", payload)
	}
	// 以原始请求信封为模板（交换源/目的地址、回填状态码），
	// 但命令号与关联号必须换成应答的，否则 codec 会按请求消息编码应答载荷。
	base := Envelope{Cmd: cmd, ReqID: uint32(seq)}
	if req != nil {
		base = *req
		base.Cmd = cmd
		base.ReqID = uint32(seq)
	}
	reply := p.envelope.BuildReply(base, payload)
	reply.Cmd = cmd
	reply.ReqID = uint32(seq)
	raw, err := p.envelope.Encode(reply)
	if err != nil {
		return err
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return p.w.Wrap(p.conn, raw)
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
	// 单向消息无关联号，信封模式下 ReqID 填 0。
	return p.write(cmd, 0, "", payload)
}

// Call 发送请求并等待应答载荷。
//
// 关联号由本连接分配（调用方不可见）：
//   - 线格式有 seq 槽位（cmd32 / envelope）时为每个请求分配唯一值，可并发；
//   - 没有槽位（cmd16）时恒为 0，同一命令单在途，重复 Call 返回 ErrInFlight。
func (p *Peer) Call(ctx context.Context, cmd uint32, payload []byte) ([]byte, error) {
	replyCmd, ok := p.m.ReplyOf(cmd)
	if !ok {
		return nil, ErrNoReply
	}
	var seq uint64
	if p.carriesSeq() {
		seq = p.nextSeq()
	}
	k := keyOf(replyCmd, seq, "")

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

	if err := p.write(cmd, seq, "", payload); err != nil {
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

// readEnvelope 处理一帧信封报文，返回 false 表示连接应关闭。
//
// 应答帧直接唤醒等待方，绝不进入业务 Handler（避免死锁）；
// 请求帧按 Cmd 分派给已注册的 Handler。
func (p *Peer) readEnvelope(body []byte) bool {
	env, err := p.envelope.Decode(body)
	if err != nil {
		// 解码失败属于协议层错误：记录后丢弃该帧，不断开连接。
		p.mu.Lock()
		obs := p.observer
		p.mu.Unlock()
		if obs != nil {
			obs(Frame{Cmd: 0, ClientID: p.ClientID()})
		}
		return true
	}

	payload := env.Body.Raw
	if env.IsResp {
		p.mu.Lock()
		obs := p.observer
		p.mu.Unlock()
		if obs != nil {
			obs(Frame{Cmd: env.Cmd, Seq: uint64(env.ReqID), ClientID: p.ClientID(), Payload: payload})
		}
		p.deliver(env.Cmd, uint64(env.ReqID), env.ReqIDStr, payload)
		return true
	}

	p.mu.Lock()
	h := p.handlers[env.Cmd]
	p.mu.Unlock()
	if h != nil {
		p.inflight.Add(1)
		go p.serve(Frame{
			Cmd: env.Cmd, Seq: uint64(env.ReqID),
			ClientID: p.ClientID(), Payload: payload,
			Envelope: &env,
		}, h)
	}
	return true
}
