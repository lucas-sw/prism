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

// Header 是从一帧中解析出的传输头字段。
//
// 字段含义由具体 HeaderCodec 决定，核心逻辑只依赖下列语义：
//   - Cmd 决定路由；
//   - ReqID 用于 pending Call 匹配（不等同业务层 taskID）；
//   - IsResp 决定该帧走「唤醒等待方」还是「上抛业务处理」。
type Header struct {
	Cmd       uint32
	ReqID     uint32
	IsResp    bool
	SrcTermID uint32
	DstTermID uint32
	Code      int32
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
	ReplyHeader(req Header, code int32) Header
}

// HeaderWire 是 FlatHeaderCodec 的定长头布局：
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
// 全部大端序，与 wire format 的 2 字节长度前缀一致。
const (
	headerLen   = 21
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
		Cmd:       binary.BigEndian.Uint32(frame[1:5]),
		ReqID:     binary.BigEndian.Uint32(frame[5:9]),
		IsResp:    frame[0]&flagIsReply != 0,
		SrcTermID: binary.BigEndian.Uint32(frame[9:13]),
		DstTermID: binary.BigEndian.Uint32(frame[13:17]),
		Code:      int32(binary.BigEndian.Uint32(frame[17:21])),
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
	binary.BigEndian.PutUint32(out[9:13], h.SrcTermID)
	binary.BigEndian.PutUint32(out[13:17], h.DstTermID)
	binary.BigEndian.PutUint32(out[17:21], uint32(h.Code))
	copy(out[headerLen:], payload)
	return out, nil
}

// ReplyHeader 以请求头为模板构造应答头，交换终端 ID。
func (c FlatHeaderCodec) ReplyHeader(req Header, code int32) Header {
	replyCmd := req.Cmd
	if c.RespCmdMask != 0 {
		replyCmd = req.Cmd | c.RespCmdMask
	}
	return Header{
		Cmd:       replyCmd,
		ReqID:     req.ReqID,
		IsResp:    true,
		SrcTermID: req.DstTermID,
		DstTermID: req.SrcTermID,
		Code:      code,
	}
}

// ValidateHeaderCodec 在装配期校验头编解码器。
func ValidateHeaderCodec(c HeaderCodec) error {
	if c == nil {
		return fmt.Errorf(
			"[prism/session:init] HeaderCodec is nil -> Hint: pass a valid HeaderCodec in session config (or configure [envelope] in the app toml)")
	}
	return nil
}
