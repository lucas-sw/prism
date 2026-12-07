package main

import (
	"fmt"
	"strings"

	"google.golang.org/protobuf/types/descriptorpb"
)

// 本文件校验 [envelope] 段：声明的信封消息必须存在于 proto 中，
// 且映射字段的类型要与 Envelope 各字段兼容。
//
// 所有校验都在写文件之前完成，避免生成出无法编译的代码。

// envelopeFieldKind 是 Envelope 各字段期望的 proto 类型。
type envelopeFieldKind int

const (
	kindUint32 envelopeFieldKind = iota // cmd / req_id / src_term_id / dst_term_id
	kindInt32                           // code
	kindBytes                           // payload（或 string）
)

// envelopeFieldSpec 把 Envelope 字段名映射到期望类型。
type envelopeFieldSpec struct {
	Name string
	Kind envelopeFieldKind
}

// envelopeFields 返回需要校验的字段清单（按 Envelope 定义顺序）。
func envelopeFields(f envelopeFieldMap) []envelopeFieldSpec {
	return []envelopeFieldSpec{
		{f.Cmd, kindUint32},
		{f.ReqID, kindUint32},
		{f.SrcTermID, kindUint32},
		{f.DstTermID, kindUint32},
		{f.Code, kindInt32},
		{f.Payload, kindBytes},
	}
}

// validateEnvelope 校验 [envelope] 段并返回规范化后的配置。
//
// message 为空表示不启用信封，此时其余键必须留空——
// 半配置状态最容易出错，直接在生成期拦住。
func validateEnvelope(ec envelopeConfig, msgs map[string]*descriptorpb.DescriptorProto) (envelopeConfig, error) {
	if ec.Message == "" {
		if ec.RespCmdMask != 0 || hasAnyEnvelopeField(ec.Fields) {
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

	byName := map[string]*descriptorpb.FieldDescriptorProto{}
	for _, f := range md.GetField() {
		byName[f.GetName()] = f
	}

	for _, spec := range envelopeFields(ec.Fields) {
		if spec.Name == "" {
			return ec, fmt.Errorf(
				"[gen:envelope] [envelope.fields] 未填写全部字段 -> Hint: cmd/req_id/src_term_id/dst_term_id/code/payload 都要给出对应的字段名")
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
	return ec, nil
}

// hasAnyEnvelopeField 判断字段映射是否被设置过。
func hasAnyEnvelopeField(f envelopeFieldMap) bool {
	return f.Cmd != "" || f.ReqID != "" || f.SrcTermID != "" ||
		f.DstTermID != "" || f.Code != "" || f.Payload != ""
}

// checkFieldKind 校验单个字段的 proto 类型是否与 Envelope 期望兼容。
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
	case kindBytes:
		// 载荷既可以是 bytes，也可以是 string。
		if actual != descriptorpb.FieldDescriptorProto_TYPE_BYTES &&
			actual != descriptorpb.FieldDescriptorProto_TYPE_STRING {
			return fmt.Errorf(
				"[gen:envelope] %s.%s 类型为 %s，期望 bytes 或 string -> Hint: Envelope 载荷 payload 用 bytes",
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
