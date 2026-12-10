package net

import (
	"errors"
	"fmt"
	"net"
	"sync"
)

// ErrListenerClosed 表示监听已关闭。
var ErrListenerClosed = errors.New("prism/net: listener closed")

// Listener 是监听端抽象。
type Listener interface {
	Accept() (net.Conn, error)
	Addr() string
	Close() error
}

// Transport 抽象「怎么连」。L3 只依赖它，不关心底层是 TCP 还是进程内。
type Transport interface {
	Listen(addr string) (Listener, error)
	Dial(addr string) (net.Conn, error)
}

// TCP 是真实 TCP 传输。
type TCP struct{}

// Listen 实现 Transport。
func (TCP) Listen(addr string) (Listener, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	return tcpListener{ln}, nil
}

// Dial 实现 Transport。
func (TCP) Dial(addr string) (net.Conn, error) { return net.Dial("tcp", addr) }

type tcpListener struct{ net.Listener }

func (l tcpListener) Addr() string { return l.Listener.Addr().String() }

// InProcessTransport 是进程内直连传输：供同进程联调与单测，不占端口。
type InProcessTransport struct {
	mu  sync.Mutex
	lns map[string]*pipeListener
}

// NewInProcessTransport 创建进程内传输实例。
func NewInProcessTransport() *InProcessTransport {
	return &InProcessTransport{lns: make(map[string]*pipeListener)}
}

// Listen 实现 Transport。addr 是任意唯一名字，如 "mem://svc"。
func (t *InProcessTransport) Listen(addr string) (Listener, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, dup := t.lns[addr]; dup {
		return nil, fmt.Errorf("prism/net: address %q already in use", addr)
	}
	ln := &pipeListener{addr: addr, conns: make(chan net.Conn, 16), done: make(chan struct{})}
	ln.onClose = func() { t.close(addr) }
	t.lns[addr] = ln
	return ln, nil
}

// Dial 实现 Transport。
func (t *InProcessTransport) Dial(addr string) (net.Conn, error) {
	t.mu.Lock()
	ln := t.lns[addr]
	t.mu.Unlock()
	if ln == nil {
		return nil, fmt.Errorf("prism/net: no listener at %q", addr)
	}
	client, server := net.Pipe()
	select {
	case ln.conns <- server:
		return client, nil
	case <-ln.done:
		_ = client.Close()
		_ = server.Close()
		return nil, ErrListenerClosed
	}
}

// close 移除监听。
func (t *InProcessTransport) close(addr string) {
	t.mu.Lock()
	delete(t.lns, addr)
	t.mu.Unlock()
}

type pipeListener struct {
	addr    string
	conns   chan net.Conn
	done    chan struct{}
	once    sync.Once
	onClose func()
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, ErrListenerClosed
	}
}

func (l *pipeListener) Addr() string { return l.addr }

func (l *pipeListener) Close() error {
	l.once.Do(func() {
		close(l.done)
		if l.onClose != nil {
			l.onClose()
		}
	})
	return nil
}

// ErrDatagramTooLarge 表示读取缓冲小于收到的数据报。
var ErrDatagramTooLarge = errors.New("prism/net: datagram larger than buffer")

// DatagramTransport 由「一报文一帧」的传输实现（如 UDP）。
//
// 会话层据此选择 FrameIO 的模式：流式需要缓冲读，
// 数据报必须整包读出后交给 L2，否则会丢字节。
type DatagramTransport interface {
	Datagram() bool
}

// IsDatagram 报告该传输是否为数据报模式。
func IsDatagram(t Transport) bool {
	d, ok := t.(DatagramTransport)
	return ok && d.Datagram()
}
