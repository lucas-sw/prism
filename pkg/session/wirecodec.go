package session

import (
	"encoding/binary"
	"fmt"

	"github.com/lucas-sw/prism/pkg/frame"
)

// WireCodec 是「定长头」线格式的编解码器：出入站共用同一份头部布局。
//
// 这是 cmd16 / cmd32 这类「命令号在帧首定长区、载荷是 protobuf」协议的统一抽象。
// 它只负责头部：不解释 protobuf 载荷，也不依赖任何业务消息类型（L2/L3 红线）。
//
// 入站：FrameLength/HeadLen/Decode 定位 cmd、seq 与载荷起点（与联动的 Framer 一致）。
// 出站：Encode 把 (cmd, seq) 写回头部，保证与入站拆包完全对称。
type WireCodec interface {
	// FrameLength 返回帧体头部字节数；头部不足即不可能是合法帧。
	FrameLength() int
	// CarriesSeq 声明该格式的头部是否携带关联号。
	//
	// false 表示无法并发多路复用：同一命令在同一连接上只允许一个在途请求。
	CarriesSeq() bool
	// Decode 从帧体解析命令号、关联号，并返回载荷切片（零拷贝）。
	Decode(body []byte) (cmd uint32, seq uint32, payload []byte, err error)
	// Encode 把 (cmd, seq) 与载荷拼成完整帧体。
	// seq 为 0 时表示该格式不携带关联号（如 cmd16）。
	Encode(cmd uint32, seq uint32, payload []byte) ([]byte, error)
}

// CmdPrefixCodec 是 cmd16 的线格式：[1B cmd][载荷]。
//
// 该格式头部不带关联号：seq 恒为 0，出站时忽略。
type CmdPrefixCodec struct{}

// FrameLength 实现 WireCodec。
func (CmdPrefixCodec) FrameLength() int { return 1 }

// CarriesSeq 实现 WireCodec：cmd16 的头部没有关联号槽位。
func (CmdPrefixCodec) CarriesSeq() bool { return false }

// Decode 实现 WireCodec。
func (CmdPrefixCodec) Decode(body []byte) (uint32, uint32, []byte, error) {
	if len(body) < 1 {
		return 0, 0, nil, frame.ErrEmptyFrame
	}
	return uint32(body[0]), 0, body[1:], nil
}

// Encode 实现 WireCodec。
func (CmdPrefixCodec) Encode(cmd uint32, _ uint32, payload []byte) ([]byte, error) {
	if cmd > 0xFF {
		return nil, fmt.Errorf("%w: cmd 0x%X exceeds cmd16 limit 0xFF", ErrCmdOutOfRange, cmd)
	}
	body := make([]byte, 1+len(payload))
	body[0] = byte(cmd)
	copy(body[1:], payload)
	return body, nil
}

// FixedHeaderCodec 是 cmd32 的线格式：[2B cmd][4B seq][载荷]，全部大端序。
type FixedHeaderCodec struct{}

// FrameLength 实现 WireCodec。
func (FixedHeaderCodec) FrameLength() int { return frame.Cmd32HeadLen }

// CarriesSeq 实现 WireCodec：cmd32 的头部携带 4 字节关联号。
func (FixedHeaderCodec) CarriesSeq() bool { return true }

// Decode 实现 WireCodec。
func (FixedHeaderCodec) Decode(body []byte) (uint32, uint32, []byte, error) {
	if len(body) < frame.Cmd32HeadLen {
		return 0, 0, nil, fmt.Errorf("%w: cmd32 head needs %d bytes, got %d", frame.ErrEmptyFrame, frame.Cmd32HeadLen, len(body))
	}
	cmd := uint32(binary.BigEndian.Uint16(body[0:2]))
	seq := binary.BigEndian.Uint32(body[2:6])
	return cmd, seq, body[frame.Cmd32HeadLen:], nil
}

// Encode 实现 WireCodec。
func (FixedHeaderCodec) Encode(cmd uint32, seq uint32, payload []byte) ([]byte, error) {
	if cmd > frame.Cmd32MaxCmd {
		return nil, fmt.Errorf("%w: cmd 0x%X exceeds cmd32 limit 0xFFFF", ErrCmdOutOfRange, cmd)
	}
	body := make([]byte, frame.Cmd32HeadLen+len(payload))
	binary.BigEndian.PutUint16(body[0:2], uint16(cmd))
	binary.BigEndian.PutUint32(body[2:6], seq)
	copy(body[frame.Cmd32HeadLen:], payload)
	return body, nil
}

// WireCodecFor 按 Framer 的具体类型选出配套的线格式。
//
// 两者的头部布局由同一组常量（frame.Cmd32HeadLen 等）定义，
// 因此这里只需判别类型即可保证出入站一致。
func WireCodecFor(f frame.Framer) (WireCodec, error) {
	switch f.(type) {
	case frame.CmdPrefixFramer:
		return CmdPrefixCodec{}, nil
	case frame.FixedHeaderFramer:
		return FixedHeaderCodec{}, nil
	}
	return nil, fmt.Errorf("%w: no wire codec for %T", ErrUnsupportedFraming, f)
}
