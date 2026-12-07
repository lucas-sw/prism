package session

import (
	"encoding/binary"
	"fmt"
)

// 本文件定义信封（Envelope）抽象。
//
// 信封用于承载业务协议自带的报文头（例如私有二进制头或 protobuf 的 Packet
// 消息），使 L2/L3 不必硬编码具体协议的字段布局。
//
// 设计约束：
//   - 本包不 import 任何业务 proto 或 apps/ 代码；
//   - 不使用泛型、反射、Functional Options；
//   - 信封是可选增强，未配置时既有 Frame/Cmd/Seq 链路完全不受影响。

// Envelope 是一条信封化的报文。
//
// 字段语义由具体 EnvelopeCodec 决定，核心逻辑只依赖下列语义：
//   - Cmd 决定路由；
//   - ReqID 用于 pending Call 匹配（不等同业务层 taskID）；
//   - IsResp 决定该帧走「唤醒等待方」还是「上抛业务处理」；
//   - Payload 是业务消息序列化后的原始字节，核心不解析其内容。
type Envelope struct {
	Cmd       uint32
	ReqID     uint32
	IsResp    bool
	SrcTermID uint32
	DstTermID uint32
	Code      int32
	Payload   []byte
	// Raw 可选：原始信封对象，供特殊审计中间件读取；核心逻辑不得依赖它。
	Raw any
}

// EnvelopeCodec 在字节帧与 Envelope 之间转换。
//
// Decode 接收 L1 递上来的单帧 []byte（不含分帧头），返回 Envelope。
// Encode 把 Envelope 序列化为可交给 L1 发送的体。
// BuildReply 以请求信封为模板构造应答信封，从而不把「应答命令号如何计算」
// 之类的具体协议规则硬编码进 pkg/interaction。
type EnvelopeCodec interface {
	Decode(frame []byte) (Envelope, error)
	Encode(env Envelope) ([]byte, error)
	BuildReply(req Envelope, payload []byte, code int32) Envelope
}

// EnvelopeWire 是 DefaultHeaderCodec 使用的定长头布局：
//
//	offset  width  field
//	0       1      flags（bit0 = IsResp）
//	1       4      cmd
//	5       4      req_id
//	9       4      src_term_id
//	13      4      dst_term_id
//	17      4      code
//	21      ...    payload
//
// 全部使用大端序，与 wire format 的 2 字节长度前缀保持一致。
const (
	envHeaderLen = 21

	envFlagResp = 0x01
)

// DefaultHeaderCodec 是内置的极简信封编解码器：
// 定长二进制头 + 原始载荷，供未配置自定义信封的简单服务开箱使用。
//
// 应答命令号规则为 req | RespCmdMask；RespCmdMask 为 0 时沿用请求命令号。
type DefaultHeaderCodec struct {
	// RespCmdMask 是应答命令号的掩码，例如 0x80。
	RespCmdMask uint32
}

// NewDefaultHeaderCodec 构造内置信封编解码器。
func NewDefaultHeaderCodec(respCmdMask uint32) DefaultHeaderCodec {
	return DefaultHeaderCodec{RespCmdMask: respCmdMask}
}

// Decode 解析一帧为 Envelope。
func (c DefaultHeaderCodec) Decode(frame []byte) (Envelope, error) {
	if len(frame) < envHeaderLen {
		return Envelope{}, fmt.Errorf(
			"[prism/session:decode] frame too short: got %d bytes, need %d -> Hint: check that the peer uses DefaultHeaderCodec or configure [envelope] matching your protocol",
			len(frame), envHeaderLen)
	}

	flags := frame[0]
	env := Envelope{
		Cmd:       binary.BigEndian.Uint32(frame[1:5]),
		ReqID:     binary.BigEndian.Uint32(frame[5:9]),
		IsResp:    flags&envFlagResp != 0,
		SrcTermID: binary.BigEndian.Uint32(frame[9:13]),
		DstTermID: binary.BigEndian.Uint32(frame[13:17]),
		Code:      int32(binary.BigEndian.Uint32(frame[17:21])),
	}
	if len(frame) > envHeaderLen {
		env.Payload = frame[envHeaderLen:]
	}
	return env, nil
}

// Encode 把 Envelope 序列化为帧体。
func (c DefaultHeaderCodec) Encode(env Envelope) ([]byte, error) {
	if env.Cmd > 0xFFFFFFFF {
		return nil, fmt.Errorf(
			"[prism/session:encode] cmd out of range: %d -> Hint: cmd must fit in uint32", env.Cmd)
	}

	out := make([]byte, envHeaderLen+len(env.Payload))
	if env.IsResp {
		out[0] = envFlagResp
	}
	binary.BigEndian.PutUint32(out[1:5], env.Cmd)
	binary.BigEndian.PutUint32(out[5:9], env.ReqID)
	binary.BigEndian.PutUint32(out[9:13], env.SrcTermID)
	binary.BigEndian.PutUint32(out[13:17], env.DstTermID)
	binary.BigEndian.PutUint32(out[17:21], uint32(env.Code))
	copy(out[envHeaderLen:], env.Payload)
	return out, nil
}

// BuildReply 以请求信封为模板构造应答。
//
// 交换 Src/Dst 终端 ID，ReqID 沿用请求值，Code 取调用方传入的状态码。
func (c DefaultHeaderCodec) BuildReply(req Envelope, payload []byte, code int32) Envelope {
	replyCmd := req.Cmd
	if c.RespCmdMask != 0 {
		replyCmd = req.Cmd | c.RespCmdMask
	}
	return Envelope{
		Cmd:       replyCmd,
		ReqID:     req.ReqID,
		IsResp:    true,
		SrcTermID: req.DstTermID,
		DstTermID: req.SrcTermID,
		Code:      code,
		Payload:   payload,
	}
}

// ValidateEnvelopeCodec 在装配期校验信封编解码器，避免在运行期才暴露配置缺失。
//
// 之所以单列一个函数而不是改既有构造函数：信封是可选增强，
// 未启用的服务不应被迫感知它的存在。
func ValidateEnvelopeCodec(c EnvelopeCodec) error {
	if c == nil {
		return fmt.Errorf(
			"[prism/session:init] EnvelopeCodec is nil -> Hint: pass a valid EnvelopeCodec in session config (or configure [envelope] in the app toml)")
	}
	return nil
}
