// Package wire 是 L2 线协议层：把「线上字节」与「一帧语义」互转。
//
// 职责边界（红线）：
//   - 认识字节：魔数、长度、校验、加解密、命令号位置；
//   - 不认识业务：不 import protobuf，不解析载荷内容。
//
// 每个连接一个 Codec 实例（见 CodecFactory），因此「按连接协商出来的
// AES 密钥」这类状态天然属于 Codec，不需要外挂表。
package wire

import (
	"errors"
	"fmt"
	"io"
)

// Frame 是 L2 交给 L3 的唯一结构。
type Frame struct {
	// Cmd 是命令号，由 L2 从帧头解出。
	Cmd uint32
	// Seq 是帧头自带的关联号；为空表示该线格式没有关联号槽位，
	// 由 L3 按「同一命令单在途」配对（不再与「0」「解析失败」混为一谈）。
	Seq string
	// IsResp 非 nil 时表示帧头自带方向标志，L3 直接采用；
	// nil 表示交给 L3 的 Matcher 按命令号判断。
	IsResp *bool
	// Payload 是已完成校验与解密的业务载荷。
	Payload []byte
	// Meta 是不透明的协议头上下文（如终端地址、状态码），
	// 回包时由 L3 原样传回，L2 自行解释。
	Meta any
}

// Codec 负责单个连接上的帧级读写。
//
// ReadFrame 从 r 里读出一整帧；r 的作用域由 L1 决定：
// TCP 是流（可连续读多帧），UDP 是单个数据报（读一次即一帧）。
type Codec interface {
	ReadFrame(r io.Reader) (Frame, error)
	WriteFrame(w io.Writer, f Frame) error
}

// CodecFactory 按连接创建 Codec。
//
// 无状态协议可返回同一个单例；有状态协议（动态密钥、压缩字典）必须
// 每连接返回独立实例。
type CodecFactory func() Codec

// FactoryOf 把无状态 Codec 包装成工厂（每次返回同一个实例）。
func FactoryOf(c Codec) CodecFactory { return func() Codec { return c } }

// ErrBadFrame 标记「这一帧本身非法，但字节已完整消费」。
//
// CRC 不符、载荷长度与声明不一致等属于此类：L3 丢弃该帧、继续读下一帧，
// 不应因此断开连接（与 IO 错误区别开）。
var ErrBadFrame = errors.New("prism/wire: bad frame")

// BadFrame 把错误标记为「坏帧」。
func BadFrame(err error) error {
	if err == nil {
		return ErrBadFrame
	}
	return fmt.Errorf("%w: %w", ErrBadFrame, err)
}
