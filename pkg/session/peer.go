package session

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	stdnet "net"

	pnet "github.com/lucas-sw/prism/pkg/net"
	"github.com/lucas-sw/prism/pkg/wire"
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
	// ErrFatal 表示处理器判定该连接不可继续：回包（若有）之后立即关闭。
	//
	// 用于「登录被拒」这类场景：拒绝之后连接不能留着，
	// 否则对端会一直等到超时，而不是立刻知道失败。
	ErrFatal = errors.New("prism/session: fatal handler error")
)

// Fatal 把错误标记为致命：handler 返回它时，会话层回包后关闭连接。
func Fatal(err error) error {
	if err == nil {
		return ErrFatal
	}
	return fmt.Errorf("%w: %w", ErrFatal, err)
}

// Frame 是 L3 交给 L4 的入站帧：命令号、关联号、设备身份与载荷一次性透传。
type Frame struct {
	Cmd uint32
	// Seq 是帧头自带的关联号；空串表示该线格式没有关联号槽位。
	Seq string
	// IsResp 非 nil 表示帧头自带方向标志（L2 已判定），nil 表示由 Matcher 判断。
	IsResp   *bool
	ClientID string
	Payload  []byte
	// Meta 是不透明的协议头上下文，回包时原样交回 L2。
	Meta any
}

// HandlerFunc 是入站处理函数。返回 (nil, err) 表示不回包。
type HandlerFunc func(ctx context.Context, f Frame) (reply []byte, err error)

// waitKey 是应答配对键。
//
// seq 为空串表示「该线格式没有关联号」——与「关联号为 0」是两种不同语义，
// 不能折叠：前者同一命令单在途，后者仍可并发。
type waitKey struct {
	cmd uint32
	seq string
}

// keyOf 由命令号与关联号构造配对键。
func keyOf(cmd uint32, seq string) waitKey { return waitKey{cmd: cmd, seq: seq} }

// Peer 是一条已建立的连接。
//
// 出站与入站共用同一个 wire.Codec 实例：协议头布局、校验、加解密
// 以及「按连接协商出来的密钥」都在 L2，本层不感知。
type Peer struct {
	lastSeen atomic.Int64
	reason   atomic.Value // string
	closeErr error        // 首个 I/O 错误（mu 保护）
	conn     stdnet.Conn
	// fio 提供「一帧」的读写作用域（TCP 流 / UDP 单包）。
	fio   *pnet.FrameIO
	codec wire.Codec
	m     Matcher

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

	// seqNo 是本连接的关联号分配器：seq 由会话层分配，业务不可见。
	seqNo atomic.Uint64
}

// SetCodec 覆盖本连接的线格式编解码器。
//
// 用于协议头布局随对端而异的场景，必须在 start 之前调用。
// L4 也可在运行期通过 Codec() 取回并更新连接级状态（如密钥交换后的 AES key）。
func (p *Peer) SetCodec(c wire.Codec) {
	p.codec = c
}

// Codec 返回本连接的线格式编解码器。
//
// 业务在密钥协商完成后可通过类型断言取回自己的实现并设置新密钥——
// 密钥逻辑属于协议与业务，会话层只负责把它交出去。
func (p *Peer) Codec() wire.Codec { return p.codec }

func newPeer(conn stdnet.Conn, fio *pnet.FrameIO, codec wire.Codec, m Matcher) *Peer {
	return &Peer{
		conn:    conn,
		fio:     fio,
		codec:   codec,
		m:       m,
		waiting: make(map[waitKey]chan []byte),
		done:    make(chan struct{}),
	}
}

func (p *Peer) start(handlers map[uint32]HandlerFunc) {
	p.handlers = handlers
	p.Touch() // 连接建立即开始计时，避免「从未发包」的连接永不判定空闲
	go p.readLoop()
}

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
			p.emit(Frame{Cmd: 0, ClientID: p.ClientID()})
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
		h := p.handlers[f.Cmd]
		p.mu.Unlock()
		if h != nil {
			p.inflight.Add(1)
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
