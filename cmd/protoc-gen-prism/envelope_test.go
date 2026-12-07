package main

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/types/descriptorpb"
)

// packetMsg 构造一个符合约定的信封消息 descriptor。
func packetMsg(name string) *descriptorpb.DescriptorProto {
	f := func(n string, t descriptorpb.FieldDescriptorProto_Type) *descriptorpb.FieldDescriptorProto {
		return &descriptorpb.FieldDescriptorProto{
			Name: proto2strp(n), Type: t.Enum(),
		}
	}
	return &descriptorpb.DescriptorProto{
		Name: proto2strp(name),
		Field: []*descriptorpb.FieldDescriptorProto{
			f("cmd", descriptorpb.FieldDescriptorProto_TYPE_UINT32),
			f("request_id", descriptorpb.FieldDescriptorProto_TYPE_UINT32),
			f("source_terminal_id", descriptorpb.FieldDescriptorProto_TYPE_UINT32),
			f("target_terminal_id", descriptorpb.FieldDescriptorProto_TYPE_UINT32),
			f("code", descriptorpb.FieldDescriptorProto_TYPE_INT32),
			f("payload", descriptorpb.FieldDescriptorProto_TYPE_BYTES),
		},
	}
}

func proto2strp(s string) *string { return &s }

// validEnvelope 返回一份合法的信封配置。
func validEnvelope() envelopeConfig {
	return envelopeConfig{
		Message:     "Packet",
		RespCmdMask: 0x80,
		Fields: envelopeFieldMap{
			Cmd: "cmd", ReqID: "request_id",
			SrcTermID: "source_terminal_id", DstTermID: "target_terminal_id",
			Code: "code", Payload: "payload",
		},
	}
}

// TestValidateEnvelopeOK 验证合法配置通过。
func TestValidateEnvelopeOK(t *testing.T) {
	msgs := map[string]*descriptorpb.DescriptorProto{"Packet": packetMsg("Packet")}
	if _, err := validateEnvelope(validEnvelope(), msgs); err != nil {
		t.Fatalf("合法配置不应报错: %v", err)
	}
}

// TestValidateEnvelopeDisabled 验证 message 为空时跳过校验。
func TestValidateEnvelopeDisabled(t *testing.T) {
	if _, err := validateEnvelope(envelopeConfig{}, nil); err != nil {
		t.Fatalf("未启用不应报错: %v", err)
	}
}

// TestValidateEnvelopeMessageNotFound 验证消息不存在时报错。
func TestValidateEnvelopeMessageNotFound(t *testing.T) {
	msgs := map[string]*descriptorpb.DescriptorProto{}
	_, err := validateEnvelope(validEnvelope(), msgs)
	if err == nil {
		t.Fatal("消息不存在应报错")
	}
	assertFormat(t, err, "[gen:envelope]", "找不到信封消息")
}

// TestValidateEnvelopeWrongFieldName 验证字段名写错时报错。
func TestValidateEnvelopeWrongFieldName(t *testing.T) {
	ec := validEnvelope()
	ec.Fields.ReqID = "nope_id"
	msgs := map[string]*descriptorpb.DescriptorProto{"Packet": packetMsg("Packet")}

	_, err := validateEnvelope(ec, msgs)
	if err == nil {
		t.Fatal("字段名写错应报错")
	}
	assertFormat(t, err, "[gen:envelope]", "不存在字段")
}

// TestValidateEnvelopeWrongFieldType 验证字段类型不兼容时报错。
func TestValidateEnvelopeWrongFieldType(t *testing.T) {
	m := packetMsg("Packet")
	// 把 cmd 改成 string，类型不再兼容。
	m.Field[0].Type = descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()
	msgs := map[string]*descriptorpb.DescriptorProto{"Packet": m}

	_, err := validateEnvelope(validEnvelope(), msgs)
	if err == nil {
		t.Fatal("类型不兼容应报错")
	}
	assertFormat(t, err, "[gen:envelope]", "期望 uint32")
}

// TestValidateEnvelopeHalfConfigured 验证半配置（有 mask 无 message）报错。
func TestValidateEnvelopeHalfConfigured(t *testing.T) {
	ec := envelopeConfig{RespCmdMask: 0x80}
	_, err := validateEnvelope(ec, nil)
	if err == nil {
		t.Fatal("半配置应报错")
	}
	assertFormat(t, err, "[gen:envelope]", "缺少 message")
}

// TestValidateEnvelopeMissingField 验证字段映射缺项时报错。
func TestValidateEnvelopeMissingField(t *testing.T) {
	ec := validEnvelope()
	ec.Fields.Payload = ""
	msgs := map[string]*descriptorpb.DescriptorProto{"Packet": packetMsg("Packet")}

	_, err := validateEnvelope(ec, msgs)
	if err == nil {
		t.Fatal("字段缺项应报错")
	}
	assertFormat(t, err, "[gen:envelope]", "未填写全部字段")
}

// assertFormat 校验错误信息统一格式：[prism/<layer>:<reason>] ... -> Hint: ...
func assertFormat(t *testing.T, err error, prefix, contains string) {
	t.Helper()
	msg := err.Error()
	if !strings.HasPrefix(msg, prefix) {
		t.Errorf("错误应以 %q 开头，得到 %q", prefix, msg)
	}
	if !strings.Contains(msg, contains) {
		t.Errorf("错误应包含 %q，得到 %q", contains, msg)
	}
	if !strings.Contains(msg, "-> Hint:") {
		t.Errorf("错误应包含 Hint，得到 %q", msg)
	}
}
