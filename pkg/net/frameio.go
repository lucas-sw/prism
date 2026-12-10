package net

import (
	"bufio"
	"bytes"
	"io"
	"net"
)

// Mode 是传输的帧边界形态。
type Mode int

const (
	// ModeStream 是字节流（TCP）：帧与帧之间没有边界，由 L2 按协议读取。
	ModeStream Mode = iota
	// ModeDatagram 是数据报（UDP）：一次读写即一帧。
	ModeDatagram
)

// DefaultDatagramSize 是单个数据报的读取上限（UDP 理论最大载荷）。
const DefaultDatagramSize = 64 * 1024

// FrameIO 提供「一帧」的读写作用域，抹平 TCP 与 UDP 的差异。
//
//   - 流模式：读用同一个 bufio.Reader（L2 可以连续读多帧），写直接落到连接；
//   - 数据报模式：每次读先摘一个完整数据报再交给 L2；写先落到内存，
//     finish 时一次写出，避免一帧被拆成多个 UDP 包。
//
// L1 不解析任何协议字节：它只保证「交给 L2 的读取作用域里，数据报是完整的」。
type FrameIO struct {
	conn net.Conn
	mode Mode
	max  int

	br  *bufio.Reader
	buf []byte
	out bytes.Buffer
}

// NewFrameIO 构造帧读写作用域。
func NewFrameIO(c net.Conn, mode Mode, max int) *FrameIO {
	if max <= 0 {
		max = DefaultDatagramSize
	}
	f := &FrameIO{conn: c, mode: mode, max: max}
	if mode == ModeStream {
		f.br = bufio.NewReader(c)
	}
	return f
}

// ReadScope 返回「下一帧」的读取作用域。
func (f *FrameIO) ReadScope() (io.Reader, error) {
	if f.mode == ModeStream {
		return f.br, nil
	}
	if f.buf == nil {
		f.buf = make([]byte, f.max)
	}
	n, err := f.conn.Read(f.buf)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, io.EOF
	}
	// 交给 L2 的是这一份数据报的副本视图；下一次读取会覆盖 buf，
	// 因此这里不能省掉切片自身的生命周期（L2 读完后即丢弃）。
	return bytes.NewReader(f.buf[:n]), nil
}

// WriteScope 返回「写一帧」的作用域；finish 必须在 L2 写完帧后调用。
func (f *FrameIO) WriteScope() (io.Writer, func() error) {
	if f.mode == ModeStream {
		return f.conn, func() error { return nil }
	}
	f.out.Reset()
	return &f.out, func() error {
		if f.out.Len() == 0 {
			return io.ErrShortWrite
		}
		_, err := f.conn.Write(f.out.Bytes())
		return err
	}
}

// Mode 返回本连接的帧边界形态。
func (f *FrameIO) Mode() Mode { return f.mode }
