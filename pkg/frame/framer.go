// Package frame 是 L2 帧解析层：帧体 → (cmd, seq, payloadStart)。
//
// 红线：零拷贝、无状态、禁止返回 proto.Message，禁止 import protobuf。
package frame

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// ErrEmptyFrame 表示帧体为空。
var ErrEmptyFrame = errors.New("prism/frame: empty body")

// Framer 在帧体里定位命令号、关联号与载荷起点。
//
// seq 是「线上头部自带」的关联号；为 0 表示该格式的关联号不在头部
// （由业务消息字段承载，见 session.ScanVarintField）。
type Framer interface {
	Locate(body []byte) (cmd uint32, seq uint32, payloadStart int, err error)
}

// Kinds 是内置分帧格式的标识，供 CodecDriver 与装配层引用。
const (
	KindCmd16 = "cmd16" // [len][1B cmd][payload]
	KindCmd32 = "cmd32" // [len][2B cmd][4B seq][payload]
)

// CmdPrefixFramer 对应 cmd16：首字节命令号，载荷紧随其后，头部不带关联号。
type CmdPrefixFramer struct{}

// Locate 实现 Framer。只读 body[0]，不切片、不拷贝。
func (CmdPrefixFramer) Locate(body []byte) (uint32, uint32, int, error) {
	if len(body) == 0 {
		return 0, 0, 0, ErrEmptyFrame
	}
	return uint32(body[0]), 0, 1, nil
}

// FixedHeaderFramer 对应 cmd32：定长头 [2B cmd][4B seq]，其后是载荷。
//
// 全部大端序，与 LengthPrefix32Wirer 的 4 字节长度前缀一致。
type FixedHeaderFramer struct{}

const (
	// Cmd32HeadLen 是 cmd32 定长头的字节数（2B cmd + 4B seq）。
	Cmd32HeadLen = 2 + 4
	// Cmd32MaxCmd 是 2 字节命令号的上限。
	Cmd32MaxCmd = 0xFFFF
)

// Locate 实现 Framer。
func (FixedHeaderFramer) Locate(body []byte) (uint32, uint32, int, error) {
	if len(body) < Cmd32HeadLen {
		return 0, 0, 0, fmt.Errorf("%w: cmd32 head needs %d bytes, got %d", ErrEmptyFrame, Cmd32HeadLen, len(body))
	}
	cmd := uint32(binary.BigEndian.Uint16(body[0:2]))
	seq := binary.BigEndian.Uint32(body[2:6])
	return cmd, seq, Cmd32HeadLen, nil
}

// WholeBodyFramer 用于「整帧就是一个消息」的协议：不做字节层面的切分。
//
// 典型场景：帧体是 protobuf Packet，命令号在消息字段里而非首字节。
// 此时 Locate 返回 cmd=0、payloadStart=0，实际命令号由信封 codec 解析，
// 由 Peer 的信封路径接管，不经过此 Framer。
type WholeBodyFramer struct{}

// Locate 返回整帧作为载荷。
func (WholeBodyFramer) Locate(body []byte) (uint32, uint32, int, error) {
	return 0, 0, 0, nil
}
