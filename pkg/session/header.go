package session

import (
	"encoding/binary"
	"fmt"
)

// 本文件定义**传输头**层（Header），与「业务消息」层正交。
//
// 分层职责：
//
//	Framer      字节流 ↔ 完整帧（L1/L2 已有，与头格式无关）
//	HeaderCodec 帧体 ↔ Header + 剩余字节（本文件）
//	MessageCodec Header.Cmd + 字节 ↔ 业务消息（由上层/生成器提供）
//
// 这样两类协议可以独立替换：
//   - CRC 校验帧只换 HeaderCodec；
//   - oneof 内联载荷只换 MessageCodec。

// Header 是会话层（L3）需要的传输头字段。
//
// 只保留会话管理真正依赖的三项语义：
//   - Cmd 决定路由；
//   - ReqID 用于 pending Call 匹配（不等同业务层 taskID）；
//   - IsResp 决定该帧走「唤醒等待方」还是「上抛业务处理」。
//
// 终端 ID、状态码等业务协议概念不属于会话层，
// 由上层 codec 自行解析后经 interaction.EnvelopeMeta 透传给业务。
type Header struct {
	Cmd    uint32
	ReqID  uint32
	IsResp bool
	// ReqIDStr 是与 ReqID 并列的字符串关联号，供 requestId 为字符串的协议使用。
	// 两者互斥：非空时优先用它做配对键，ReqID 视为无效。
	ReqIDStr string
	// Reserved 是业务协议自带的头部保留区，会话层原样搬运、不解释。
	// 用于在保持线格式兼容的前提下承载终端地址、状态码等字段。
	Reserved []byte
}

// HeaderCodec 只做「帧体 ↔ 头 + 剩余字节」，不认识任何业务消息类型。
//
// 它要回答的问题只有一个：**头占多少字节，各字段在哪里**。
type HeaderCodec interface {
	// DecodeHeader 切出头部字段，返回剩余字节（即载荷原始字节）。
	DecodeHeader(frame []byte) (Header, []byte, error)
	// EncodeHeader 把头部与载荷拼回帧体。
	EncodeHeader(h Header, payload []byte) ([]byte, error)
	// ReplyHeader 以请求头为模板构造应答头（命令号规则由本实现决定）。
	ReplyHeader(req Header) Header
}

// HeaderWire 是 FlatHeaderCodec 的定长头布局：
//
//	offset  width  field
//	0       1      flags（bit0 = IsResp）
//	1       4      cmd
//	5       4      req_id
//	9       12     reserved（不透明保留区，会话层不解释）
//	21      ...    payload
//
// 保留区用于承载业务协议自带的字段（终端地址、状态码等）。
// 会话层只原样搬运，不读不写——既保持线格式稳定，
// 又不让 L3 依赖任何业务协议概念。
//
// 全部大端序，与 wire format 的 2 字节长度前缀一致。
const (
	headerLen   = 21
	reservedLen = 12
	flagIsReply = 0x01
)

// FlatHeaderCodec 是无校验、无扩展的定长头实现，供简单服务开箱使用。
//
// 应答命令号规则为 req | RespCmdMask；RespCmdMask 为 0 时沿用请求命令号。
type FlatHeaderCodec struct {
	RespCmdMask uint32
}

// NewFlatHeaderCodec 构造定长头编解码器。
func NewFlatHeaderCodec(respCmdMask uint32) FlatHeaderCodec {
	return FlatHeaderCodec{RespCmdMask: respCmdMask}
}

// DecodeHeader 切出头部，返回载荷字节。
func (c FlatHeaderCodec) DecodeHeader(frame []byte) (Header, []byte, error) {
	if len(frame) < headerLen {
		return Header{}, nil, fmt.Errorf(
			"[prism/session:header] frame too short: got %d bytes, need %d -> Hint: check that the peer uses the same header layout, or implement a HeaderCodec matching your protocol",
			len(frame), headerLen)
	}
	h := Header{
		Cmd:      binary.BigEndian.Uint32(frame[1:5]),
		ReqID:    binary.BigEndian.Uint32(frame[5:9]),
		IsResp:   frame[0]&flagIsReply != 0,
		Reserved: append([]byte(nil), frame[9:headerLen]...),
	}
	var payload []byte
	if len(frame) > headerLen {
		payload = frame[headerLen:]
	}
	return h, payload, nil
}

// EncodeHeader 拼回帧体。
func (c FlatHeaderCodec) EncodeHeader(h Header, payload []byte) ([]byte, error) {
	out := make([]byte, headerLen+len(payload))
	if h.IsResp {
		out[0] = flagIsReply
	}
	binary.BigEndian.PutUint32(out[1:5], h.Cmd)
	binary.BigEndian.PutUint32(out[5:9], h.ReqID)
	// 保留区原样写回：会话层不解释其内容。
	copy(out[9:headerLen], h.Reserved)
	copy(out[headerLen:], payload)
	return out, nil
}

// ReplyHeader 以请求头为模板构造应答头。
//
// 终端 ID 的交换由上层 codec 依据自己的协议字段完成。
func (c FlatHeaderCodec) ReplyHeader(req Header) Header {
	replyCmd := req.Cmd
	if c.RespCmdMask != 0 {
		replyCmd = req.Cmd | c.RespCmdMask
	}
	return Header{Cmd: replyCmd, ReqID: req.ReqID, IsResp: true, ReqIDStr: req.ReqIDStr, Reserved: req.Reserved}
}

// ValidateHeaderCodec 在装配期校验头编解码器。
func ValidateHeaderCodec(c HeaderCodec) error {
	if c == nil {
		return fmt.Errorf(
			"[prism/session:init] HeaderCodec is nil -> Hint: pass a valid HeaderCodec in session config (or configure [envelope] in the app toml)")
	}
	return nil
}
