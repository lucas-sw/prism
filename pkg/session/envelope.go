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
//   - Body 承载业务消息，形态由 codec 决定（见 EnvelopeBody）。
type Envelope struct {
	Cmd       uint32
	ReqID     uint32
	IsResp    bool
	SrcTermID uint32
	DstTermID uint32
	Code      int32
	Body      EnvelopeBody
	// Raw 可选：原始信封对象，供特殊审计中间件读取；核心逻辑不得依赖它。
	Raw any
}

// EnvelopeBody 承载业务消息，支持三种常见的协议形态：
//
//	形态 A  载荷是独立 bytes 字段：codec 填 Raw，调用方按 Cmd 查表反序列化；
//	形态 B  载荷是具体消息字段或 oneof：codec 自己就是类型判别，直接填 Msg；
//	形态 C  扁平报文（命令号只是消息的普通字段）：codec 填 Msg，整条即业务消息。
//
// Raw 与 Msg 互斥且至多一个非零。「用哪个字段决定序列化类型」由 codec 回答，
// 而不是由框架假定。
//
// Msg 使用 any 而非 proto.Message：L2 必须与序列化格式无关
// （archtest 红线：pkg/session 不得 import protobuf）。
// 上层拿到 Msg 后按自己的协议断言成具体类型使用。
type EnvelopeBody struct {
	Raw []byte // 原始载荷字节（形态 A）
	Msg any    // 已解出的业务消息（形态 B / C）；由上层断言成具体类型
}

// IsZero 判断载荷是否为空。
func (b EnvelopeBody) IsZero() bool { return len(b.Raw) == 0 && b.Msg == nil }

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
		env.Body = EnvelopeBody{Raw: frame[envHeaderLen:]}
	}
	return env, nil
}

// Encode 把 Envelope 序列化为帧体。
func (c DefaultHeaderCodec) Encode(env Envelope) ([]byte, error) {
	payload, err := env.Body.toBytes()
	if err != nil {
		return nil, err
	}

	out := make([]byte, envHeaderLen+len(payload))
	if env.IsResp {
		out[0] = envFlagResp
	}
	binary.BigEndian.PutUint32(out[1:5], env.Cmd)
	binary.BigEndian.PutUint32(out[5:9], env.ReqID)
	binary.BigEndian.PutUint32(out[9:13], env.SrcTermID)
	binary.BigEndian.PutUint32(out[13:17], env.DstTermID)
	binary.BigEndian.PutUint32(out[17:21], uint32(env.Code))
	copy(out[envHeaderLen:], payload)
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
		Body:      EnvelopeBody{Raw: payload},
	}
}

// toBytes 把载荷统一成字节流用于编码。
//
// 形态 B/C 的 Msg 不能在此序列化——L2 不认识任何序列化格式。
// 调用方应在交给 L2 之前把消息序列化进 Raw，或使用覆盖了 Encode 的 codec。
func (b EnvelopeBody) toBytes() ([]byte, error) {
	hasRaw := len(b.Raw) > 0
	hasMsg := b.Msg != nil
	switch {
	case hasRaw && hasMsg:
		return nil, fmt.Errorf(
			"[prism/session:body] EnvelopeBody carries both Raw and Msg -> Hint: set exactly one of Raw (pre-serialized) or Msg (decoded message)")
	case hasMsg:
		return nil, fmt.Errorf(
			"[prism/session:body] EnvelopeBody.Msg is set but DefaultHeaderCodec can only encode Raw -> Hint: marshal the message into Raw first, or use an EnvelopeCodec whose Encode handles Msg")
	}
	return b.Raw, nil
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
