package wire

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strconv"
)

var (
	// ErrShortFrame 表示字节不足以构成一帧。
	ErrShortFrame = errors.New("prism/wire: short frame")
	// ErrEmptyFrame 表示帧体长度为 0。
	ErrEmptyFrame = errors.New("prism/wire: empty frame")
	// ErrFrameTooLarge 表示帧长超过上限。
	ErrFrameTooLarge = errors.New("prism/wire: frame exceeds limit")
	// ErrCmdOutOfRange 表示命令号超出该格式的字段宽度。
	ErrCmdOutOfRange = errors.New("prism/wire: command number out of range")
)

// LenCmdCodec 是通用线格式：[len][cmd][seq?][payload]。
//
// 长度字段只表示其后的帧体长度（与常见私有协议一致），
// 通过字段宽度与字节序覆盖 cmd16 / cmd32 这类布局：
//
//	cmd16：LenBytes=2 CmdBytes=1            → [2B len][1B cmd][payload]
//	cmd32：LenBytes=4 CmdBytes=2 SeqBytes=4 → [4B len][2B cmd][4B seq][payload]
type LenCmdCodec struct {
	LenBytes  int  // 长度字段宽度：2 或 4，0 视为 2
	CmdBytes  int  // 命令号宽度：1 或 2，0 视为 1
	SeqBytes  int  // 关联号宽度：0 表示无槽位，支持 4
	BigEndian bool // true 为大端（prism 内置格式），false 为小端
	MaxFrame  int  // 帧体上限，0 表示 64KiB
}

func (c LenCmdCodec) lenBytes() int {
	if c.LenBytes <= 0 {
		return 2
	}
	return c.LenBytes
}

// CarriesSeq 表示该线格式是否有可复用的关联号槽位。
// session 用它决定 Call 是否分配 seq；Cmd32 有 4 字节槽位，Cmd16 没有。
func (c LenCmdCodec) CarriesSeq() bool { return c.SeqBytes > 0 }

func (c LenCmdCodec) cmdBytes() int {
	if c.CmdBytes <= 0 {
		return 1
	}
	return c.CmdBytes
}

func (c LenCmdCodec) limit() int {
	if c.MaxFrame <= 0 {
		return 64 * 1024
	}
	return c.MaxFrame
}

func (c LenCmdCodec) order() binary.ByteOrder {
	if c.BigEndian {
		return binary.BigEndian
	}
	return binary.LittleEndian
}

// HeadLen 返回一帧头部的固定字节数（长度字段 + 命令号 + 关联号）。
func (c LenCmdCodec) HeadLen() int {
	return c.lenBytes() + c.cmdBytes() + c.SeqBytes
}

// ReadFrame 实现 Codec。
func (c LenCmdCodec) ReadFrame(r io.Reader) (Frame, error) {
	var lb [4]byte
	if _, err := io.ReadFull(r, lb[:c.lenBytes()]); err != nil {
		return Frame{}, err
	}
	var n int
	if c.lenBytes() == 4 {
		n = int(c.order().Uint32(lb[:4]))
	} else {
		n = int(c.order().Uint16(lb[:2]))
	}
	if n < c.cmdBytes() {
		return Frame{}, fmt.Errorf("%w: body %d < cmd width %d", ErrShortFrame, n, c.cmdBytes())
	}
	if n > c.limit() {
		return Frame{}, fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, n, c.limit())
	}

	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return Frame{}, err
	}

	f := Frame{}
	off := 0
	switch c.cmdBytes() {
	case 2:
		f.Cmd = uint32(c.order().Uint16(body[off : off+2]))
	default:
		f.Cmd = uint32(body[off])
	}
	off += c.cmdBytes()

	if c.SeqBytes == 4 {
		f.Seq = strconv.FormatUint(uint64(c.order().Uint32(body[off:off+4])), 10)
		off += 4
	}
	f.Payload = body[off:]
	return f, nil
}

// WriteFrame 实现 Codec。
func (c LenCmdCodec) WriteFrame(w io.Writer, f Frame) error {
	cmdMax := uint32(0xFF)
	if c.cmdBytes() == 2 {
		cmdMax = 0xFFFF
	}
	if f.Cmd > cmdMax {
		return fmt.Errorf("%w: 0x%X exceeds %d-byte field", ErrCmdOutOfRange, f.Cmd, c.cmdBytes())
	}

	body := make([]byte, c.HeadLen()-c.lenBytes()+len(f.Payload))
	off := 0
	if c.cmdBytes() == 2 {
		c.order().PutUint16(body[off:off+2], uint16(f.Cmd))
	} else {
		body[off] = byte(f.Cmd)
	}
	off += c.cmdBytes()

	if c.SeqBytes == 0 && f.Seq != "" {
		return fmt.Errorf("prism/wire: 该线格式没有关联号槽位，不能携带 seq %q -> Hint: 换用带 SeqBytes 的 Codec", f.Seq)
	}
	if c.SeqBytes == 4 {
		var seq uint32
		if f.Seq != "" {
			v, err := strconv.ParseUint(f.Seq, 10, 32)
			if err != nil {
				return fmt.Errorf("prism/wire: invalid seq %q: %w", f.Seq, err)
			}
			seq = uint32(v)
		}
		c.order().PutUint32(body[off:off+4], seq)
		off += 4
	}
	copy(body[off:], f.Payload)

	if len(body) == 0 {
		return ErrEmptyFrame
	}
	if len(body) > c.limit() {
		return fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, len(body), c.limit())
	}

	var lb [4]byte
	if c.lenBytes() == 4 {
		c.order().PutUint32(lb[:4], uint32(len(body)))
	} else {
		if len(body) > 0xFFFF {
			return fmt.Errorf("%w: body %d exceeds 2-byte length", ErrFrameTooLarge, len(body))
		}
		c.order().PutUint16(lb[:2], uint16(len(body)))
	}
	if _, err := w.Write(lb[:c.lenBytes()]); err != nil {
		return err
	}
	_, err := w.Write(body)
	return err
}
