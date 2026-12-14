package session

import (
	"context"
	"sync"

	stdnet "net"

	pnet "github.com/lucas-sw/prism/pkg/net"
	"github.com/lucas-sw/prism/pkg/wire"
)

// Server 是监听方：维护连接与设备身份寻址表。
type Server struct {
	ln        pnet.Listener
	transport pnet.Transport
	factory   wire.CodecFactory
	mode      pnet.Mode
	m         Matcher
	build     func(*Peer) map[uint32]HandlerFunc
	reg       *PeerRegistry

	peerCh   chan *Peer
	closeOne sync.Once
	mu       sync.Mutex
	stopping bool
}

// Listen 启动监听。
func Listen(t pnet.Transport, addr string, factory wire.CodecFactory, m Matcher, build func(*Peer) map[uint32]HandlerFunc) (*Server, error) {
	return ListenWith(NewPeerRegistry(), t, addr, factory, m, build)
}

// ListenWith 使用调用方提供的注册表启动监听。
func ListenWith(reg *PeerRegistry, t pnet.Transport, addr string, factory wire.CodecFactory, m Matcher, build func(*Peer) map[uint32]HandlerFunc) (*Server, error) {
	if reg == nil {
		reg = NewPeerRegistry()
	}
	ln, err := t.Listen(addr)
	if err != nil {
		return nil, err
	}
	s := &Server{
		ln:        ln,
		transport: t,
		factory:   factory,
		mode:      modeOf(t),
		m:         m,
		build:     build,
		reg:       reg,
		peerCh:    make(chan *Peer, 16),
	}
	go s.acceptLoop()
	return s, nil
}

func (s *Server) acceptLoop() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		p := newPeer(conn, pnet.NewFrameIO(conn, s.mode, 0), s.factory(), s.m)
		// 关闭即摘表：不再为每条连接单独起一个等 Done 的 goroutine。
		p.onClose = func() { s.reg.Remove(p) }
		s.mu.Lock()
		if s.stopping {
			s.mu.Unlock()
			_ = p.Close()
			return
		}
		s.reg.Add(p)
		s.mu.Unlock()
		p.start(s.build(p))
		select {
		case s.peerCh <- p:
		default:
		}
	}
}

// Addr 返回监听地址。
func (s *Server) Addr() string { return s.ln.Addr() }

// Peers 返回全部连接快照。
func (s *Server) Peers() []*Peer { return s.reg.All() }

// WaitPeer 等待首个连接。
func (s *Server) WaitPeer(ctx context.Context) (*Peer, error) {
	select {
	case p := <-s.peerCh:
		return p, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Bind 绑定设备身份。
func (s *Server) Bind(p *Peer, clientID string) error { return s.reg.Bind(p, clientID) }

// To 按设备身份寻址。
func (s *Server) To(clientID string) (*Peer, bool) { return s.reg.To(clientID) }

// StopAccept 停止接收新连接（有序关闭第 1 步）。
func (s *Server) StopAccept() error {
	var err error
	s.closeOne.Do(func() {
		s.mu.Lock()
		s.stopping = true
		s.mu.Unlock()
		err = s.ln.Close()
	})
	return err
}

// Drain 停止已有连接的新入站处理，再等待全部在途工作结束（有序关闭第 2 步）。
// 应答仍可被读取，关闭钩子也可以继续发消息。
func (s *Server) Drain(ctx context.Context) error {
	peers := s.reg.All()
	for _, p := range peers {
		p.StopInbound()
	}
	for _, p := range peers {
		if err := p.Drain(ctx); err != nil {
			return err
		}
	}
	return nil
}

// CloseAll 关闭全部连接（有序关闭最后一步）。
func (s *Server) CloseAll() error {
	for _, p := range s.reg.All() {
		_ = p.Close()
	}
	return nil
}

// Close 立即停止监听并关闭全部连接（不做在途等待，Shutdown 的简化版）。
func (s *Server) Close() error {
	err := s.StopAccept()
	if e := s.CloseAll(); e != nil && err == nil {
		err = e
	}
	return err
}

// Shutdown 按序关闭：停止接收 → 等待在途 → 关闭连接。
func (s *Server) Shutdown(ctx context.Context) error {
	_ = s.StopAccept()
	if err := s.Drain(ctx); err != nil {
		_ = s.CloseAll()
		return err
	}
	return s.CloseAll()
}

// Dial 建立单条连接；device 是本端身份（客户端由配置注入，可为空）。
func Dial(t pnet.Transport, addr string, factory wire.CodecFactory, m Matcher, device string, build func(*Peer) map[uint32]HandlerFunc) (*Peer, error) {
	conn, err := t.Dial(addr)
	if err != nil {
		return nil, err
	}
	p := newPeer(conn, pnet.NewFrameIO(conn, modeOf(t), 0), factory(), m)
	p.setClientID(device)
	p.start(build(p))
	return p, nil
}

var _ stdnet.Conn = (stdnet.Conn)(nil)

// modeOf 由传输决定帧边界形态：UDP 一报文一帧，其余按流处理。
func modeOf(t pnet.Transport) pnet.Mode {
	if pnet.IsDatagram(t) {
		return pnet.ModeDatagram
	}
	return pnet.ModeStream
}
