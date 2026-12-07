package net

import (
	"fmt"
	"io"
	"net"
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
	return &udpListener{pc: pc}, nil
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

// udpListener 用 PacketConn 模拟 Listener：每次 Accept 返回一个「面向单对端」的连接。
type udpListener struct {
	pc net.PacketConn
}

// Accept 等待一个来自新对端的报文，并返回绑定该对端的连接。
//
// 实现方式：先在共享 PacketConn 上读一条报文，记录来源地址，
// 之后该连接的所有 Read 都只接受来自同一地址的报文。
func (l *udpListener) Accept() (net.Conn, error) {
	buf := make([]byte, udpMaxDatagram)
	for {
		n, from, err := l.pc.ReadFrom(buf)
		if err != nil {
			return nil, err
		}
		c := &udpConn{pc: l.pc, peer: from, first: append([]byte(nil), buf[:n]...)}
		return c, nil
	}
}

// Close 关闭底层监听。
func (l *udpListener) Close() error { return l.pc.Close() }

// Addr 返回监听地址。
func (l *udpListener) Addr() string { return l.pc.LocalAddr().String() }

// udpMaxDatagram 是单报文缓冲上限。
const udpMaxDatagram = 64 * 1024

// udpConn 把一个共享 PacketConn 收敛成「只与某个对端通信」的连接。
type udpConn struct {
	pc    net.PacketConn
	peer  net.Addr
	first []byte // Accept 时已读出、尚未交付的报文

	writeTimeout time.Duration
	readTimeout  time.Duration
}

// Read 读取一个 datagram。
func (c *udpConn) Read(b []byte) (int, error) {
	if len(c.first) > 0 {
		n := copy(b, c.first)
		c.first = c.first[n:]
		return n, nil
	}
	if c.readTimeout > 0 {
		_ = c.pc.SetReadDeadline(time.Now().Add(c.readTimeout))
	}
	buf := make([]byte, udpMaxDatagram)
	for {
		n, from, err := c.pc.ReadFrom(buf)
		if err != nil {
			return 0, err
		}
		// 只接受来自已绑定对端的报文；其他来源丢弃。
		if from.String() != c.peer.String() {
			continue
		}
		return copy(b, buf[:n]), nil
	}
}

// Write 向绑定对端发送一个 datagram。
func (c *udpConn) Write(b []byte) (int, error) {
	if c.writeTimeout > 0 {
		_ = c.pc.SetWriteDeadline(time.Now().Add(c.writeTimeout))
	}
	return c.pc.WriteTo(b, c.peer)
}

// Close 关闭连接。
//
// 注意：底层 PacketConn 由 Listener 共享，这里不关闭它。
func (c *udpConn) Close() error { return nil }

// LocalAddr 返回本地地址。
func (c *udpConn) LocalAddr() net.Addr { return c.pc.LocalAddr() }

// RemoteAddr 返回对端地址。
func (c *udpConn) RemoteAddr() net.Addr { return c.peer }

// SetDeadline 同时设置读写超时。
func (c *udpConn) SetDeadline(t time.Time) error {
	c.readTimeout = time.Until(t)
	c.writeTimeout = c.readTimeout
	return nil
}

// SetReadDeadline 设置读超时。
func (c *udpConn) SetReadDeadline(t time.Time) error {
	c.readTimeout = time.Until(t)
	return nil
}

// SetWriteDeadline 设置写超时。
func (c *udpConn) SetWriteDeadline(t time.Time) error {
	c.writeTimeout = time.Until(t)
	return nil
}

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
