package session

import (
	"context"
	"errors"
	"sync"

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
)

// SeqExtractor 从载荷中提取流水号（wire 扫描，不反序列化）。
type SeqExtractor func(payload []byte) (uint64, bool)

// Frame 是 L3 交给 L4 的入站帧：命令号、流水号、设备身份与载荷一次性透传。
type Frame struct {
	Cmd      uint32
	Seq      uint64
	ClientID string
	Payload  []byte
}

// HandlerFunc 是入站处理函数。返回 (nil, err) 表示不回包。
type HandlerFunc func(ctx context.Context, f Frame) (reply []byte, err error)

type waitKey struct {
	cmd uint32
	seq uint64
}

// Peer 是一条已建立的连接。
type Peer struct {
	conn stdnet.Conn
	w    pnet.Wirer
	f    pframe.Framer
	m    Matcher

	writeMu sync.Mutex

	mu         sync.Mutex
	observer   func(Frame)
	extractors map[uint32]SeqExtractor
	waiting    map[waitKey]chan []byte
	handlers   map[uint32]HandlerFunc
	key        string

	inflight sync.WaitGroup
	done     chan struct{}
	closed   sync.Once
}

func newPeer(conn stdnet.Conn, w pnet.Wirer, f pframe.Framer, m Matcher) *Peer {
	return &Peer{
		conn:       conn,
		w:          w,
		f:          f,
		m:          m,
		extractors: make(map[uint32]SeqExtractor),
		waiting:    make(map[waitKey]chan []byte),
		done:       make(chan struct{}),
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

// SetExtractor 注册某条请求/应答命令的流水号提取函数。
func (p *Peer) SetExtractor(cmd uint32, fn SeqExtractor) {
	p.mu.Lock()
	if fn == nil {
		delete(p.extractors, cmd)
	} else {
		p.extractors[cmd] = fn
	}
	p.mu.Unlock()
}

func (p *Peer) extract(cmd uint32, payload []byte) uint64 {
	p.mu.Lock()
	fn := p.extractors[cmd]
	p.mu.Unlock()
	if fn == nil {
		return 0
	}
	v, ok := fn(payload)
	if !ok {
		return 0
	}
	return v
}

// Close 关闭连接。
func (p *Peer) Close() error {
	var err error
	p.closed.Do(func() {
		close(p.done)
		err = p.conn.Close()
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
		cmd, start, err := p.f.Locate(body)
		if err != nil || start < 0 || start > len(body) {
			continue
		}
		payload := body[start:]

		seq := p.extract(cmd, payload)
		if p.m.IsReply(cmd) {
			p.mu.Lock()
			obs := p.observer
			p.mu.Unlock()
			if obs != nil {
				obs(Frame{Cmd: cmd, Seq: seq, ClientID: p.ClientID(), Payload: payload})
			}
			p.deliver(cmd, seq, payload)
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

func (p *Peer) deliver(replyCmd uint32, seq uint64, payload []byte) {
	p.mu.Lock()
	ch := p.waiting[waitKey{replyCmd, seq}]
	if ch == nil && seq != 0 {
		ch = p.waiting[waitKey{replyCmd, 0}]
	}
	if ch != nil {
		delete(p.waiting, waitKey{replyCmd, seq})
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

func (p *Peer) serve(f Frame, h HandlerFunc) {
	defer p.inflight.Done()
	reply, err := h(context.Background(), f)
	if err != nil || reply == nil {
		return
	}
	replyCmd, ok := p.m.ReplyOf(f.Cmd)
	if !ok {
		return
	}
	_ = p.write(replyCmd, reply)
}

func (p *Peer) write(cmd uint32, payload []byte) error {
	body := make([]byte, 1+len(payload))
	body[0] = byte(cmd)
	copy(body[1:], payload)

	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return p.w.Wrap(p.conn, body)
}

// Send 发送单向消息；连接不在线时返回 ErrOffline。
func (p *Peer) Send(cmd uint32, _ uint64, payload []byte) error {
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
	return p.write(cmd, payload)
}

// Call 发送请求并等待应答载荷。
//
// 并发语义由 seq 决定：
//   - 注册了 SeqExtractor 的命令按 (应答号, seq) 匹配，可并发；
//   - 否则按应答号匹配，同命令单在途，重复 Call 立即返回 ErrInFlight。
func (p *Peer) Call(ctx context.Context, cmd uint32, seq uint64, payload []byte) ([]byte, error) {
	replyCmd, ok := p.m.ReplyOf(cmd)
	if !ok {
		return nil, ErrNoReply
	}
	k := waitKey{replyCmd, seq}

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

	if err := p.write(cmd, payload); err != nil {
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
