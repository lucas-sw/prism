package main

import (
	"fmt"
	"strings"

	"google.golang.org/protobuf/types/descriptorpb"
)

// 本文件校验 [envelope] 段：声明的信封消息必须存在于 proto 中，
// 且映射字段的类型与载荷形态要自洽。
//
// 所有校验都在写文件之前完成，避免生成出无法编译的代码。

// 载荷形态。决定「哪个字段承载业务消息」以及 codec 如何交付它。
const (
	payloadBytes   = "bytes"   // 独立 bytes 字段，交给调用方按 Cmd 反序列化
	payloadMessage = "message" // 具体 message 字段，codec 直接交付该消息
	payloadOneof   = "oneof"   // oneof 字段，codec 依命中的分支交付消息
	payloadNone    = "none"    // 无载荷字段：整条信封即业务消息（扁平协议）
)

// envelopeFieldKind 是 Envelope 固定字段期望的 proto 类型。
type envelopeFieldKind int

const (
	kindUint32 envelopeFieldKind = iota // cmd / req_id / src_term_id / dst_term_id
	kindInt32                           // code
)

// envelopeFieldSpec 把 Envelope 字段名映射到期望类型。
type envelopeFieldSpec struct {
	Name string
	Kind envelopeFieldKind
}

// envelopeFields 返回需要校验的固定字段清单（按 Envelope 定义顺序）。
//
// payload 单独按形态处理，不在其中。
func envelopeFields(f envelopeFieldMap) []envelopeFieldSpec {
	return []envelopeFieldSpec{
		{f.Cmd, kindUint32},
		{f.ReqID, kindUint32},
		{f.SrcTermID, kindUint32},
		{f.DstTermID, kindUint32},
		{f.Code, kindInt32},
	}
}

// validateEnvelope 校验 [envelope] 段并返回规范化后的配置。
//
// message 为空表示不启用信封，此时其余键必须留空——
// 半配置状态最容易出错，直接在生成期拦住。
func validateEnvelope(ec envelopeConfig, msgs map[string]*descriptorpb.DescriptorProto) (envelopeConfig, error) {
	// 二进制头模式走另一条校验路径（binaryheader.go），此处直接放行。
	if len(ec.BinaryHeader) > 0 {
		return ec, nil
	}
	if ec.Message == "" {
		if ec.RespCmdMask != 0 || ec.PayloadKind != "" || hasAnyEnvelopeField(ec.Fields) {
			return ec, fmt.Errorf(
				"[gen:envelope] [envelope] 段缺少 message 却设置了其他键 -> Hint: 要么补上 message = \"Packet\"，要么整段删除")
		}
		return ec, nil
	}

	md, ok := msgs[ec.Message]
	if !ok {
		return ec, fmt.Errorf(
			"[gen:envelope] 在 proto 中找不到信封消息 %q -> Hint: 确认消息名与大小写，或用 message = \"<Packet 的实际名字>\"",
			ec.Message)
	}

	kind := ec.PayloadKind
	if kind == "" {
		// 未声明时按 payload 字段是否存在推断，保持既有配置继续可用。
		if ec.Fields.Payload == "" {
			kind = payloadNone
		} else {
			kind = payloadBytes
		}
	}
	switch kind {
	case payloadBytes, payloadMessage, payloadOneof, payloadNone:
	default:
		return ec, fmt.Errorf(
			"[gen:envelope] payload_kind = %q 无效 -> Hint: 取值 bytes（默认）| message | oneof | none",
			kind)
	}
	ec.PayloadKind = kind

	byName := map[string]*descriptorpb.FieldDescriptorProto{}
	for _, f := range md.GetField() {
		byName[f.GetName()] = f
	}

	for _, spec := range envelopeFields(ec.Fields) {
		if spec.Name == "" {
			return ec, fmt.Errorf(
				"[gen:envelope] [envelope.fields] 未填写全部固定字段 -> Hint: cmd/req_id/src_term_id/dst_term_id/code 都要给出对应的字段名")
		}
		fd, ok := byName[spec.Name]
		if !ok {
			return ec, fmt.Errorf(
				"[gen:envelope] 消息 %s 中不存在字段 %q -> Hint: 检查 [envelope.fields] 里的字段名是否与 proto 一致",
				ec.Message, spec.Name)
		}
		if err := checkFieldKind(ec.Message, fd, spec.Kind); err != nil {
			return ec, err
		}
	}

	if err := validatePayload(ec, md, byName); err != nil {
		return ec, err
	}
	return ec, nil
}

// validatePayload 按载荷形态校验 payload 字段。
func validatePayload(ec envelopeConfig, md *descriptorpb.DescriptorProto, byName map[string]*descriptorpb.FieldDescriptorProto) error {
	switch ec.PayloadKind {
	case payloadNone:
		if ec.Fields.Payload != "" {
			return fmt.Errorf(
				"[gen:envelope] payload_kind = none 时不应设置 [envelope.fields].payload -> Hint: 删掉 payload，或改用 bytes/message/oneof")
		}
		return nil

	case payloadBytes, payloadMessage, payloadOneof:
		if ec.Fields.Payload == "" {
			return fmt.Errorf(
				"[gen:envelope] payload_kind = %s 时必须给出 [envelope.fields].payload -> Hint: 填上承载业务消息的字段名",
				ec.PayloadKind)
		}
		fd, ok := byName[ec.Fields.Payload]
		if !ok {
			// oneof 不在 field 列表里，单独在 oneof_decl 中查找。
			if ec.PayloadKind == payloadOneof && hasOneof(md, ec.Fields.Payload) {
				return nil
			}
			return fmt.Errorf(
				"[gen:envelope] 消息 %s 中不存在字段 %q -> Hint: 检查 [envelope.fields].payload 是否与 proto 一致",
				ec.Message, ec.Fields.Payload)
		}
		return checkPayloadType(ec, fd)
	}
	return nil
}

// checkPayloadType 校验指定形态下 payload 字段的类型是否匹配。
func checkPayloadType(ec envelopeConfig, fd *descriptorpb.FieldDescriptorProto) error {
	actual := fd.GetType()
	name := fd.GetName()

	switch ec.PayloadKind {
	case payloadBytes:
		if actual != descriptorpb.FieldDescriptorProto_TYPE_BYTES &&
			actual != descriptorpb.FieldDescriptorProto_TYPE_STRING {
			return fmt.Errorf(
				"[gen:envelope] %s.%s 类型为 %s，payload_kind = bytes 期望 bytes 或 string -> Hint: 若载荷是具体消息，改用 payload_kind = \"message\" 或 \"oneof\"",
				ec.Message, name, protoTypeName(actual))
		}
	case payloadMessage, payloadOneof:
		if actual != descriptorpb.FieldDescriptorProto_TYPE_MESSAGE {
			return fmt.Errorf(
				"[gen:envelope] %s.%s 类型为 %s，payload_kind = %s 期望 message -> Hint: 把载荷声明成具体的消息类型",
				ec.Message, name, ec.PayloadKind, protoTypeName(actual))
		}
	}
	return nil
}

// hasOneof 判断消息是否声明了指定名字的 oneof。
func hasOneof(md *descriptorpb.DescriptorProto, name string) bool {
	for _, o := range md.GetOneofDecl() {
		if o.GetName() == name {
			return true
		}
	}
	return false
}

// hasAnyEnvelopeField 判断字段映射是否被设置过。
func hasAnyEnvelopeField(f envelopeFieldMap) bool {
	return f.Cmd != "" || f.ReqID != "" || f.SrcTermID != "" ||
		f.DstTermID != "" || f.Code != "" || f.Payload != ""
}

// checkFieldKind 校验单个固定字段的 proto 类型是否与 Envelope 期望兼容。
func checkFieldKind(msg string, fd *descriptorpb.FieldDescriptorProto, want envelopeFieldKind) error {
	actual := fd.GetType()
	fieldName := fd.GetName()

	switch want {
	case kindUint32:
		if actual != descriptorpb.FieldDescriptorProto_TYPE_UINT32 {
			return fmt.Errorf(
				"[gen:envelope] %s.%s 类型为 %s，期望 uint32 -> Hint: Envelope 的命令号/关联号/终端 ID 统一用 uint32",
				msg, fieldName, protoTypeName(actual))
		}
	case kindInt32:
		// 允许 int32；sint32 语义相同也放行。
		if actual != descriptorpb.FieldDescriptorProto_TYPE_INT32 &&
			actual != descriptorpb.FieldDescriptorProto_TYPE_SINT32 {
			return fmt.Errorf(
				"[gen:envelope] %s.%s 类型为 %s，期望 int32 -> Hint: Envelope 状态码 code 用 int32",
				msg, fieldName, protoTypeName(actual))
		}
	}
	return nil
}

// protoTypeName 把 descriptor 类型转成可读名字。
func protoTypeName(t descriptorpb.FieldDescriptorProto_Type) string {
	name := strings.TrimPrefix(t.String(), "TYPE_")
	return strings.ToLower(name)
}
