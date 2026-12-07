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

// 关联号字段的实际类型标记。
const kindReqIDString = "string"

const (
	kindUint32 envelopeFieldKind = iota // src_term_id / dst_term_id
	kindInt32                           // code
	kindCmd                             // cmd：整型或 enum
	kindReqID                           // req_id：整型或 string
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
		{f.Cmd, kindCmd},
		{f.ReqID, kindReqID},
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
	// 二进制头模式走另一条校验路径（binaryheader.go）。
	if len(ec.BinaryHeader) > 0 || ec.Message == "" {
		return validateEnvelopeDisabled(ec)
	}

	md, err := lookupEnvelopeMessage(ec.Message, msgs)
	if err != nil {
		return ec, err
	}
	if ec, err = normalizePayloadKind(ec); err != nil {
		return ec, err
	}
	if ec, err = validateEnvelopeFields(ec, md, msgs); err != nil {
		return ec, err
	}
	if err := validatePayload(ec, md, msgs); err != nil {
		return ec, err
	}
	return ec, nil
}

// validateEnvelopeDisabled 处理未启用信封的情况：其余键必须留空。
func validateEnvelopeDisabled(ec envelopeConfig) (envelopeConfig, error) {
	if len(ec.BinaryHeader) > 0 {
		return ec, nil
	}
	if ec.RespCmdMask != 0 || ec.PayloadKind != "" || hasAnyEnvelopeField(ec.Fields) {
		return ec, fmt.Errorf(
			"[gen:envelope] [envelope] 段缺少 message 却设置了其他键 -> Hint: 要么补上 message = \"Packet\"，要么整段删除")
	}
	return ec, nil
}

// lookupEnvelopeMessage 在 descriptor 中查找信封消息。
func lookupEnvelopeMessage(name string, msgs map[string]*descriptorpb.DescriptorProto) (*descriptorpb.DescriptorProto, error) {
	md, ok := msgs[name]
	if !ok {
		return nil, fmt.Errorf(
			"[gen:envelope] 在 proto 中找不到信封消息 %q -> Hint: 确认消息名与大小写，或用 message = \"<Packet 的实际名字>\"", name)
	}
	return md, nil
}

// normalizePayloadKind 补全并校验载荷形态。
func normalizePayloadKind(ec envelopeConfig) (envelopeConfig, error) {
	if ec.PayloadKind == "" {
		// 未声明时按 payload 字段是否存在推断，保持既有配置可用。
		if ec.Fields.Payload == "" {
			ec.PayloadKind = payloadNone
		} else {
			ec.PayloadKind = payloadBytes
		}
	}
	switch ec.PayloadKind {
	case payloadBytes, payloadMessage, payloadOneof, payloadNone:
		return ec, nil
	}
	return ec, fmt.Errorf(
		"[gen:envelope] payload_kind = %q 无效 -> Hint: 取值 bytes（默认）| message | oneof | none", ec.PayloadKind)
}

// validateEnvelopeFields 校验固定字段，并记录类型供生成器使用。
func validateEnvelopeFields(ec envelopeConfig, md *descriptorpb.DescriptorProto,
	msgs map[string]*descriptorpb.DescriptorProto) (envelopeConfig, error) {

	for _, spec := range envelopeFields(ec.Fields) {
		if spec.Name == "" {
			// 只有 cmd 是必需字段；其余均按协议可选。
			// 缺省时不校验、不记录类型，生成器会跳过对应赋值。
			if spec.Kind == kindCmd {
				return ec, fmt.Errorf(
					"[gen:envelope] [envelope.fields] 缺少 cmd -> Hint: 必须指明命令号字段名，如 cmd = \"command\"")
			}
			continue
		}
		path := parseFieldPath(spec.Name)
		fd, err := resolvePath(ec.Message, md, path, msgs)
		if err != nil {
			return ec, err
		}
		if err := checkFieldKind(ec.Message, path.String(), fd, spec.Kind); err != nil {
			return ec, err
		}
		recordFieldKind(&ec, spec.Kind, fd)
	}
	return ec, nil
}

// recordFieldKind 记录 cmd/req_id 的实际类型，供生成器插入类型转换。
func recordFieldKind(ec *envelopeConfig, kind envelopeFieldKind, fd *descriptorpb.FieldDescriptorProto) {
	switch kind {
	case kindCmd:
		ec.CmdKind = typeCategory(fd.GetType())
		if fd.GetType() == descriptorpb.FieldDescriptorProto_TYPE_ENUM {
			ec.CmdGoType = goTypeNameFromProto(fd.GetTypeName())
		}
	case kindReqID:
		if fd.GetType() == descriptorpb.FieldDescriptorProto_TYPE_STRING {
			ec.ReqIDKind = kindReqIDString
		} else {
			ec.ReqIDKind = "int"
		}
	}
}

// validatePayload 按载荷形态校验 payload 字段。
func validatePayload(ec envelopeConfig, md *descriptorpb.DescriptorProto, msgs map[string]*descriptorpb.DescriptorProto) error {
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
		path := parseFieldPath(ec.Fields.Payload)
		fd, err := resolvePath(ec.Message, md, path, msgs)
		if err != nil {
			// oneof 不在 field 列表里，单独在 oneof_decl 中查找。
			if ec.PayloadKind == payloadOneof && hasOneof(md, ec.Fields.Payload) {
				return nil
			}
			return err
		}
		return checkPayloadType(ec, path.String(), fd)
	}
	return nil
}

// checkPayloadType 校验指定形态下 payload 字段的类型是否匹配。
func checkPayloadType(ec envelopeConfig, name string, fd *descriptorpb.FieldDescriptorProto) error {
	actual := fd.GetType()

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
func checkFieldKind(msg, fieldName string, fd *descriptorpb.FieldDescriptorProto, want envelopeFieldKind) error {
	actual := fd.GetType()

	switch want {
	case kindCmd:
		// 命令号允许整型或 enum（DCPS 用 OpssCommand 枚举）。
		if !isIntegerLike(actual) {
			return fmt.Errorf(
				"[gen:envelope] %s.%s 类型为 %s，命令号需整型或 enum -> Hint: 用 uint32/enum 声明 command 字段",
				msg, fieldName, protoTypeName(actual))
		}
	case kindReqID:
		// 关联号允许整型或 string（DCPS 用 string requestId）。
		if !isIntegerLike(actual) && actual != descriptorpb.FieldDescriptorProto_TYPE_STRING {
			return fmt.Errorf(
				"[gen:envelope] %s.%s 类型为 %s，关联号需整型或 string -> Hint: 用 uint32/uint64/string 声明 requestId 字段",
				msg, fieldName, protoTypeName(actual))
		}
	case kindUint32:
		if actual != descriptorpb.FieldDescriptorProto_TYPE_UINT32 {
			return fmt.Errorf(
				"[gen:envelope] %s.%s 类型为 %s，期望 uint32 -> Hint: 终端 ID 统一用 uint32",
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

// isIntegerLike 判断 proto 类型是否可按整型读写（含 enum）。
func isIntegerLike(t descriptorpb.FieldDescriptorProto_Type) bool {
	switch t {
	case descriptorpb.FieldDescriptorProto_TYPE_ENUM,
		descriptorpb.FieldDescriptorProto_TYPE_UINT32,
		descriptorpb.FieldDescriptorProto_TYPE_UINT64,
		descriptorpb.FieldDescriptorProto_TYPE_INT32,
		descriptorpb.FieldDescriptorProto_TYPE_INT64,
		descriptorpb.FieldDescriptorProto_TYPE_SINT32,
		descriptorpb.FieldDescriptorProto_TYPE_SINT64,
		descriptorpb.FieldDescriptorProto_TYPE_FIXED32,
		descriptorpb.FieldDescriptorProto_TYPE_FIXED64,
		descriptorpb.FieldDescriptorProto_TYPE_SFIXED32,
		descriptorpb.FieldDescriptorProto_TYPE_SFIXED64:
		return true
	}
	return false
}

// typeCategory 把 proto 类型归类为生成器可识别的类别。
func typeCategory(t descriptorpb.FieldDescriptorProto_Type) string {
	switch t {
	case descriptorpb.FieldDescriptorProto_TYPE_ENUM:
		return "enum"
	case descriptorpb.FieldDescriptorProto_TYPE_UINT32:
		return "uint32"
	case descriptorpb.FieldDescriptorProto_TYPE_INT32,
		descriptorpb.FieldDescriptorProto_TYPE_SINT32:
		return "int32"
	case descriptorpb.FieldDescriptorProto_TYPE_UINT64,
		descriptorpb.FieldDescriptorProto_TYPE_FIXED64:
		return "uint64"
	case descriptorpb.FieldDescriptorProto_TYPE_INT64,
		descriptorpb.FieldDescriptorProto_TYPE_SINT64,
		descriptorpb.FieldDescriptorProto_TYPE_SFIXED64:
		return "int64"
	}
	return "uint32"
}

// goTypeNameFromProto 从 ".pkg.EnumName" 取 Go 类型名部分。
func goTypeNameFromProto(full string) string {
	name := strings.TrimPrefix(full, ".")
	if i := strings.LastIndex(name, "."); i >= 0 {
		name = name[i+1:]
	}
	return goFieldName(name)
}
