// Package frame 是 L2 帧解析层：帧体 → (cmd, payloadStart)。
//
// 红线：零拷贝、无状态、禁止返回 proto.Message，禁止 import protobuf。
package frame

import "errors"

// ErrEmptyFrame 表示帧体为空。
var ErrEmptyFrame = errors.New("prism/frame: empty body")

// Framer 在帧体里定位命令号与载荷起点。
type Framer interface {
	Locate(body []byte) (cmd uint32, payloadStart int, err error)
}

// CmdPrefixFramer 对应 CMD_PREFIX：首字节命令号，载荷紧随其后。
type CmdPrefixFramer struct{}

// Locate 实现 Framer。只读 body[0]，不切片、不拷贝。
func (CmdPrefixFramer) Locate(body []byte) (uint32, int, error) {
	if len(body) == 0 {
		return 0, 0, ErrEmptyFrame
	}
	return uint32(body[0]), 1, nil
}

// WholeBodyFramer 用于「整帧就是一个消息」的协议：不做字节层面的切分。
//
// 典型场景：帧体是 protobuf Packet，命令号在消息字段里而非首字节。
// 此时 Locate 返回 cmd=0、payloadStart=0，实际命令号由信封 codec 解析，
// 由 Peer 的信封路径接管，不经过此 Framer。
type WholeBodyFramer struct{}

// Locate 返回整帧作为载荷。
func (WholeBodyFramer) Locate(body []byte) (uint32, int, error) {
	return 0, 0, nil
}
