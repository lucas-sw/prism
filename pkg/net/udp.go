package net

import (
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// 本文件实现 UDP 传输。
//
// UDP 与 TCP 的差异在于「一次 Read 对应一个 datagram」，
// 因此 Split 必须按报文边界工作，不能按流累积。
// Wirer 的 Split 接口对 UDP 仍然适用：一次读取即一帧。

// UDP 是基于数据报的 Transport 实现。
//
// 连接语义：Dial 返回的 Conn 已绑定对端地址（net.DialUDP），
// 因此 Read 只收到该对端的报文；Listen 侧则用 ReadFrom 记录来源。
type UDP struct{}

// Listen 在 addr 上启动 UDP 监听。
func (UDP) Listen(addr string) (Listener, error) {
	pc, err := net.ListenPacket("udp", addr)
	if err != nil {
		return nil, fmt.Errorf(
			"[prism/net:udp] listen %s failed: %w -> Hint: 端口可能被占用，或地址不可用", addr, err)
	}
	l := &udpListener{
		pc:       pc,
		acceptCh: make(chan *udpConn, udpAcceptBacklog),
		peers:    make(map[string]*udpConn),
		closed:   make(chan struct{}),
		readDone: make(chan struct{}),
	}
	go l.readLoop()
	return l, nil
}

// Dial 建立到 addr 的 UDP 连接。
func (UDP) Dial(addr string) (net.Conn, error) {
	raddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, fmt.Errorf(
			"[prism/net:udp] resolve %s failed: %w -> Hint: 检查地址格式 host:port", addr, err)
	}
	conn, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		return nil, fmt.Errorf(
			"[prism/net:udp] dial %s failed: %w -> Hint: 对端可能未监听", addr, err)
	}
	return conn, nil
}

// udpListener 用 PacketConn 模拟 Listener：每个对端对应一条「逻辑连接」。
//
// 共享的 PacketConn 只能有一个读者，否则多对端会串包（谁抢到算谁的）。
// 因此这里由 readLoop 统一收包，再按来源地址分发到各连接的接收队列；
// Accept 只负责把新对端对应的连接交给上层。
type udpListener struct {
	pc       net.PacketConn
	acceptCh chan *udpConn

	mu     sync.Mutex
	peers  map[string]*udpConn // 对端地址 → 连接
	closed chan struct{}

	closeOnce sync.Once
	readDone  chan struct{}
}

// udpAcceptBacklog 是待 Accept 的连接上限；超出后丢弃新对端，避免无界增长。
const udpAcceptBacklog = 64

// udpRecvBacklog 是单连接待读报文上限；满了直接丢弃（UDP 本就允许丢包）。
const udpRecvBacklog = 64

// Accept 返回一个新对端的连接。同一对端只会返回一次。
func (l *udpListener) Accept() (net.Conn, error) {
	select {
	case <-l.closed:
		return nil, ErrListenerClosed
	default:
	}
	select {
	case c := <-l.acceptCh:
		return c, nil
	case <-l.closed:
		return nil, ErrListenerClosed
	}
}

// readLoop 是唯一的收包者：按来源分发，读到错误（含 Close）即退出。
func (l *udpListener) readLoop() {
	defer close(l.readDone)
	buf := make([]byte, udpMaxDatagram)
	for {
		n, from, err := l.pc.ReadFrom(buf)
		if err != nil {
			return
		}
		payload := append([]byte(nil), buf[:n]...)
		key := from.String()

		l.mu.Lock()
		if l.peers == nil { // 已 Close
			l.mu.Unlock()
			return
		}
		c := l.peers[key]
		isNew := c == nil
		if isNew {
			c = newUDPConn(l.pc, from)
			c.onClose = l.remove
			l.peers[key] = c
		}
		l.mu.Unlock()

		c.enqueue(payload)
		if !isNew {
			continue
		}
		select {
		case l.acceptCh <- c:
		default: // Accept 积压：丢弃这个新对端
			c.close()
		}
	}
}

// remove 在连接关闭时把它从分发表摘掉。
func (l *udpListener) remove(c *udpConn) {
	l.mu.Lock()
	if l.peers != nil {
		if old := l.peers[c.peer.String()]; old == c {
			delete(l.peers, c.peer.String())
		}
	}
	l.mu.Unlock()
}

// Close 关闭监听：停读循环、关闭全部子连接。
func (l *udpListener) Close() error {
	l.closeOnce.Do(func() {
		close(l.closed)
		_ = l.pc.Close() // 让 readLoop 的 ReadFrom 立刻返回
		l.mu.Lock()
		peers := l.peers
		l.peers = nil
		l.mu.Unlock()
		for _, c := range peers {
			c.close()
		}
		<-l.readDone
	})
	return nil
}

// Addr 返回监听地址。
func (l *udpListener) Addr() string { return l.pc.LocalAddr().String() }

// udpMaxDatagram 是单报文缓冲上限。
const udpMaxDatagram = 64 * 1024

// udpConn 把一个共享 PacketConn 收敛成「只与某个对端通信」的连接。
//
// 报文由 udpListener.readLoop 投递到 recvCh；写仍然直接走共享 PacketConn。
type udpConn struct {
	pc   net.PacketConn
	peer net.Addr

	recvCh chan []byte
	done   chan struct{}
	once   sync.Once

	mu            sync.Mutex
	readDeadline  time.Time
	writeDeadline time.Time

	onClose func(*udpConn)
}

func newUDPConn(pc net.PacketConn, peer net.Addr) *udpConn {
	return &udpConn{
		pc:     pc,
		peer:   peer,
		recvCh: make(chan []byte, udpRecvBacklog),
		done:   make(chan struct{}),
	}
}

// enqueue 非阻塞投递；队列满时丢弃该报文，绝不阻塞主读循环。
func (c *udpConn) enqueue(p []byte) {
	select {
	case c.recvCh <- p:
	default:
	}
}

// Read 读取一个 datagram（来自已绑定对端）。
func (c *udpConn) Read(b []byte) (int, error) {
	c.mu.Lock()
	deadline := c.readDeadline
	c.mu.Unlock()

	var timeout <-chan time.Time
	if !deadline.IsZero() {
		d := time.Until(deadline)
		if d <= 0 {
			return 0, errTimeout{}
		}
		t := time.NewTimer(d)
		defer t.Stop()
		timeout = t.C
	}

	select {
	case p := <-c.recvCh:
		return copy(b, p), nil
	case <-c.done:
		return 0, net.ErrClosed
	case <-timeout:
		return 0, errTimeout{}
	}
}

// Write 向绑定对端发送一个 datagram。
func (c *udpConn) Write(b []byte) (int, error) {
	select {
	case <-c.done:
		return 0, net.ErrClosed
	default:
	}
	c.mu.Lock()
	deadline := c.writeDeadline
	c.mu.Unlock()
	if !deadline.IsZero() {
		_ = c.pc.SetWriteDeadline(deadline)
	}
	return c.pc.WriteTo(b, c.peer)
}

// Close 关闭连接：从 Listener 的分发表摘除，并唤醒阻塞中的 Read。
//
// 底层 PacketConn 由 Listener 共享，这里不关闭它。
func (c *udpConn) Close() error {
	c.close()
	return nil
}

func (c *udpConn) close() {
	c.once.Do(func() {
		close(c.done)
		if c.onClose != nil {
			c.onClose(c)
		}
	})
}

// LocalAddr 返回本地地址。
func (c *udpConn) LocalAddr() net.Addr { return c.pc.LocalAddr() }

// RemoteAddr 返回对端地址。
func (c *udpConn) RemoteAddr() net.Addr { return c.peer }

// SetDeadline 同时设置读写超时；零值表示清除。
func (c *udpConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = deadlineOf(t)
	c.writeDeadline = c.readDeadline
	c.mu.Unlock()
	return nil
}

// SetReadDeadline 设置读超时；零值表示清除。
func (c *udpConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = deadlineOf(t)
	c.mu.Unlock()
	return nil
}

// SetWriteDeadline 设置写超时；零值表示清除。
func (c *udpConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.writeDeadline = deadlineOf(t)
	c.mu.Unlock()
	return nil
}

// deadlineOf 把「零值 = 清除」翻译成绝对时间。
func deadlineOf(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t
}

// errTimeout 实现 net.Error，供上层按超时识别。
type errTimeout struct{}

func (errTimeout) Error() string   { return "prism/net: i/o timeout" }
func (errTimeout) Timeout() bool   { return true }
func (errTimeout) Temporary() bool { return true }

// DatagramWirer 用于「一次读写即一个报文」的传输。
//
// 与 LengthPrefixWirer 的区别：
//   - 不依赖长度前缀判断边界（datagram 自带边界）；
//   - 可选校验首尾魔数，不匹配则丢弃该报文。
type DatagramWirer struct {
	// Magic 报文首部必须匹配的字节序列，nil 表示不校验。
	Magic []byte
	// Tail 报文尾部必须匹配的字节序列，nil 表示不校验。
	Tail []byte
	// Strip 是否在交付时剥掉首尾魔数。
	Strip bool
}

// Split 读取一个报文并做首尾校验。
func (w DatagramWirer) Split(r io.Reader) ([]byte, error) {
	buf := make([]byte, udpMaxDatagram)
	n, err := r.Read(buf)
	if err != nil {
		return nil, err
	}
	body := buf[:n]

	if len(w.Magic) > 0 {
		if len(body) < len(w.Magic) || string(body[:len(w.Magic)]) != string(w.Magic) {
			return nil, fmt.Errorf(
				"[prism/net:datagram] 报文缺少前导魔数 %x -> Hint: 对端协议不匹配，或报文损坏", w.Magic)
		}
	}
	if len(w.Tail) > 0 {
		if len(body) < len(w.Tail) || string(body[len(body)-len(w.Tail):]) != string(w.Tail) {
			return nil, fmt.Errorf(
				"[prism/net:datagram] 报文缺少尾部标记 %x -> Hint: 报文可能被截断", w.Tail)
		}
	}
	if w.Strip {
		start, end := 0, len(body)
		if len(w.Magic) > 0 {
			start = len(w.Magic)
		}
		if len(w.Tail) > 0 {
			end -= len(w.Tail)
		}
		if start > end {
			return nil, fmt.Errorf("[prism/net:datagram] 首尾标记长度超过报文长度 %d", len(body))
		}
		return body[start:end], nil
	}
	return body, nil
}

// Wrap 发送一个报文，按需补齐首尾标记。
func (w DatagramWirer) Wrap(wr io.Writer, body []byte) error {
	out := body
	if len(w.Magic) > 0 || len(w.Tail) > 0 {
		out = make([]byte, 0, len(w.Magic)+len(body)+len(w.Tail))
		out = append(out, w.Magic...)
		out = append(out, body...)
		out = append(out, w.Tail...)
	}
	_, err := wr.Write(out)
	return err
}
