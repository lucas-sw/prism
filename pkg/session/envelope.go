package session

import (
	"encoding/binary"
	"fmt"
)

// 本文件定义**信封**层：把「传输头」与「业务消息」组合成一次收发单元。
//
// 正交分层（自下而上）：
//
//	Framer       字节流 ↔ 完整帧        （L1/L2，与头格式无关）
//	HeaderCodec  帧体 ↔ Header + 载荷字节（本包 header.go，与业务类型无关）
//	MessageCodec Header.Cmd + 字节 ↔ 消息 （上层提供，与头格式无关）
//	EnvelopeCodec 组合前两者，供 L3/L4 使用
//
// 拆开的好处：CRC 帧只需换 HeaderCodec，oneof 内联载荷只需换 MessageCodec。

// Envelope 是一条信封化的报文，只承载会话层关心的字段。
//
// 终端 ID、状态码等业务元信息不进本结构：
// 由上层 codec 解析后经 interaction.EnvelopeMeta 透传。
type Envelope struct {
	Cmd    uint32
	ReqID  uint32
	IsResp bool
	// ReqIDStr 非空时用它做配对键（字符串关联号协议）。
	ReqIDStr string
	// Reserved 是业务协议的头部保留区，会话层原样搬运。
	Reserved []byte
	Body     EnvelopeBody
	// Raw 可选：原始信封对象，供特殊审计中间件读取；核心逻辑不得依赖它。
	Raw any
}

// EnvelopeBody 承载业务消息，支持两种交付方式：
//
//	Raw  载荷是字节流，需由 MessageCodec 按 Cmd 解码（形态 A/C）
//	Msg  载荷已被 HeaderCodec 解出（oneof 内联载荷，形态 B）
//
// Msg 使用 any 而非 proto.Message：L2 必须与序列化格式无关
// （archtest 红线：pkg/session 不得 import protobuf）。
type EnvelopeBody struct {
	Raw []byte // 原始载荷字节
	Msg any    // 已解出的业务消息；由上层断言成具体类型
}

// IsZero 判断载荷是否为空。
func (b EnvelopeBody) IsZero() bool { return len(b.Raw) == 0 && b.Msg == nil }

// MessageCodec 在「命令号 + 字节」与业务消息之间转换，不认识任何头格式。
//
// 典型实现由 protoc-gen-prism 生成：命令号 → 具体类型的 switch，零反射。
// 若协议载荷已由 HeaderCodec 解析（oneof 形态），可以不实现本接口。
type MessageCodec interface {
	// DecodeMessage 按命令号把字节解成业务消息。
	DecodeMessage(cmd uint32, payload []byte) (any, error)
	// EncodeMessage 把业务消息编码成字节。
	EncodeMessage(cmd uint32, msg any) ([]byte, error)
}

// EnvelopeCodec 是 HeaderCodec 与 MessageCodec 的组合。
//
// 它对外只暴露「一帧字节 ↔ 一条 Envelope」，
// 内部则把头的解析与消息的编解码分派给两个互不知情的实现。
type EnvelopeCodec interface {
	Decode(frame []byte) (Envelope, error)
	Encode(env Envelope) ([]byte, error)
	BuildReply(req Envelope, payload []byte) Envelope
}

// EnvelopePipeline 把 HeaderCodec 与可选的 MessageCodec 组合成 EnvelopeCodec。
//
// MessageCodec 可以为 nil：此时载荷以 Raw 形式原样交出，
// 由上层（如 controller）自行解码，适用于已自行掌握命令表的场景。
type EnvelopePipeline struct {
	Header  HeaderCodec
	Message MessageCodec
}

// NewEnvelopePipeline 构造信封管线。
func NewEnvelopePipeline(header HeaderCodec, message MessageCodec) *EnvelopePipeline {
	return &EnvelopePipeline{Header: header, Message: message}
}

// Decode 解析一帧为 Envelope。
//
// 若 HeaderCodec 未给出已解出的消息，且配置了 MessageCodec，
// 则按 Cmd 解码载荷；解码失败时保留 Raw 以便调用方回退处理。
func (p *EnvelopePipeline) Decode(frame []byte) (Envelope, error) {
	if err := ValidateHeaderCodec(p.Header); err != nil {
		return Envelope{}, err
	}
	h, payload, err := p.Header.DecodeHeader(frame)
	if err != nil {
		return Envelope{}, err
	}

	env := Envelope{
		Cmd:      h.Cmd,
		ReqID:    h.ReqID,
		IsResp:   h.IsResp,
		ReqIDStr: h.ReqIDStr,
		Reserved: h.Reserved,
		Body:     EnvelopeBody{Raw: payload},
	}
	if len(payload) == 0 {
		return env, nil
	}
	if p.Message == nil {
		return env, nil
	}

	msg, err := p.Message.DecodeMessage(h.Cmd, payload)
	if err != nil {
		return env, fmt.Errorf(
			"[prism/session:decode] cmd 0x%02X payload decode failed: %w -> Hint: check that MessageCodec knows this command, or read Envelope.Body.Raw directly", h.Cmd, err)
	}
	env.Body = EnvelopeBody{Msg: msg}
	return env, nil
}

// Encode 把 Envelope 编码成帧体。
//
// 体若已是消息则先经 MessageCodec 编码，再交 HeaderCodec 拼头。
func (p *EnvelopePipeline) Encode(env Envelope) ([]byte, error) {
	if err := ValidateHeaderCodec(p.Header); err != nil {
		return nil, err
	}

	payload := env.Body.Raw
	if env.Body.Msg != nil {
		if p.Message == nil {
			return nil, fmt.Errorf(
				"[prism/session:encode] Envelope.Body.Msg is set but no MessageCodec configured -> Hint: marshal the message into Body.Raw, or pass a MessageCodec to NewEnvelopePipeline")
		}
		raw, err := p.Message.EncodeMessage(env.Cmd, env.Body.Msg)
		if err != nil {
			return nil, fmt.Errorf(
				"[prism/session:encode] cmd 0x%02X payload encode failed: %w -> Hint: check the message type matches the command table", env.Cmd, err)
		}
		payload = raw
	}
	return p.Header.EncodeHeader(Header{
		Cmd:      env.Cmd,
		ReqID:    env.ReqID,
		IsResp:   env.IsResp,
		ReqIDStr: env.ReqIDStr,
		Reserved: env.Reserved,
	}, payload)
}

// BuildReply 以请求为模板构造应答，命令号规则由 HeaderCodec 决定。
//
// 终端 ID 的交换与状态码的写入属于业务协议，由上层 codec 处理。
func (p *EnvelopePipeline) BuildReply(req Envelope, payload []byte) Envelope {
	h := p.Header.ReplyHeader(Header{
		Cmd:      req.Cmd,
		ReqID:    req.ReqID,
		IsResp:   req.IsResp,
		ReqIDStr: req.ReqIDStr,
		Reserved: req.Reserved,
	})
	return Envelope{
		Cmd:      h.Cmd,
		ReqID:    h.ReqID,
		IsResp:   h.IsResp,
		ReqIDStr: h.ReqIDStr,
		Reserved: h.Reserved,
		Body:     EnvelopeBody{Raw: payload},
	}
}

// ValidateEnvelopeCodec 在装配期校验信封编解码器。
func ValidateEnvelopeCodec(c EnvelopeCodec) error {
	if c == nil {
		return fmt.Errorf(
			"[prism/session:init] EnvelopeCodec is nil -> Hint: pass a valid EnvelopeCodec in session config (or configure [envelope] in the app toml)")
	}
	return nil
}

// ReplyWithCode 兼容旧版 BuildReply(req, payload, code) 的签名。
//
// 旧版把状态码作为第三个参数；新版由 Header.Reserved 承载业务字段，
// 因此这里把 code 写入预留位置（保留区前 4 字节，大端）。
//
// 手写 codec 若仍按旧签名实现，可实现下面的 LegacyReplyCodec 后经本函数适配。
func ReplyWithCode(c EnvelopeCodec, req Envelope, payload []byte, code int32) Envelope {
	reply := c.BuildReply(req, payload)
	if len(reply.Reserved) >= 4 {
		binary.BigEndian.PutUint32(reply.Reserved[len(reply.Reserved)-4:], uint32(code))
	}
	return reply
}
