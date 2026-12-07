package gen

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
	assertFormat(t, err, "[gen:envelope]", "命令号需整型或 enum")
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

// TestValidateEnvelopeMissingFixedField 验证固定字段缺项时报错。
func TestValidateEnvelopeMissingFixedField(t *testing.T) {
	ec := validEnvelope()
	ec.Fields.Cmd = "" // cmd 必需
	msgs := map[string]*descriptorpb.DescriptorProto{"Packet": packetMsg("Packet")}

	_, err := validateEnvelope(ec, msgs)
	if err == nil {
		t.Fatal("缺 cmd 应报错")
	}
	assertFormat(t, err, "[gen:envelope]", "缺少 cmd")
}

// TestValidateEnvelopePayloadKindInferred 验证未写 payload_kind 时的推断：
// 有 payload 字段按 bytes，没有则按 none。
func TestValidateEnvelopePayloadKindInferred(t *testing.T) {
	msgs := map[string]*descriptorpb.DescriptorProto{"Packet": packetMsg("Packet")}

	// 有 payload 字段 -> bytes
	got, err := validateEnvelope(validEnvelope(), msgs)
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	if got.PayloadKind != payloadBytes {
		t.Fatalf("应推断为 bytes，得到 %q", got.PayloadKind)
	}

	// 无 payload 字段 -> none
	ec := validEnvelope()
	ec.Fields.Payload = ""
	got, err = validateEnvelope(ec, msgs)
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	if got.PayloadKind != payloadNone {
		t.Fatalf("应推断为 none，得到 %q", got.PayloadKind)
	}
}

// TestValidateEnvelopePayloadKindMessage 验证 payload_kind = message 要求 message 类型。
func TestValidateEnvelopePayloadKindMessage(t *testing.T) {
	// Packet 的 payload 是 bytes，声明 message 形态应报错。
	ec := validEnvelope()
	ec.PayloadKind = payloadMessage
	msgs := map[string]*descriptorpb.DescriptorProto{"Packet": packetMsg("Packet")}

	_, err := validateEnvelope(ec, msgs)
	if err == nil {
		t.Fatal("类型不匹配应报错")
	}
	assertFormat(t, err, "[gen:envelope]", "期望 message")
}

// TestValidateEnvelopePayloadKindNoneRejectsPayload 验证 none 形态不允许写 payload。
func TestValidateEnvelopePayloadKindNoneRejectsPayload(t *testing.T) {
	ec := validEnvelope()
	ec.PayloadKind = payloadNone
	msgs := map[string]*descriptorpb.DescriptorProto{"Packet": packetMsg("Packet")}

	_, err := validateEnvelope(ec, msgs)
	if err == nil {
		t.Fatal("none 形态带 payload 应报错")
	}
	assertFormat(t, err, "[gen:envelope]", "不应设置")
}

// TestValidateEnvelopeBadPayloadKind 验证非法 payload_kind 报错。
func TestValidateEnvelopeBadPayloadKind(t *testing.T) {
	ec := validEnvelope()
	ec.PayloadKind = "whatever"
	msgs := map[string]*descriptorpb.DescriptorProto{"Packet": packetMsg("Packet")}

	_, err := validateEnvelope(ec, msgs)
	if err == nil {
		t.Fatal("非法形态应报错")
	}
	assertFormat(t, err, "[gen:envelope]", "无效")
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

// TestParseGoPackageStrict 验证 configs 模式下 go_package 的严格校验。
func TestParseGoPackageStrict(t *testing.T) {
	ok := []string{
		"example.com/x/protocol/dev;devpb",
		"github.com/a/b/protocol/sensor;sensorpb",
	}
	for _, gp := range ok {
		if _, _, err := parseGoPackage(gp, "d.proto", true); err != nil {
			t.Errorf("%q 应通过，得到 %v", gp, err)
		}
	}

	bad := map[string]string{
		"":                            "缺少 option go_package",
		"example.com/x/protocol/dev":  "未显式指定包名",
		"example.com/x/gen/dev;devpb": "必须以 /protocol/<名字> 结尾",
		"dev;devpb":                   "必须以 /protocol/<名字> 结尾",
	}
	for gp, want := range bad {
		_, _, err := parseGoPackage(gp, "d.proto", true)
		if err == nil {
			t.Errorf("%q 应报错", gp)
			continue
		}
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q 错误应含 %q，得到 %v", gp, want, err)
		}
	}
}

// TestParseGoPackageLoose 验证旧 apps/ 布局不受严格校验影响。
func TestParseGoPackageLoose(t *testing.T) {
	for _, gp := range []string{
		"example.com/x/apps/ceis/proto;ceispb",
		"example.com/x/apps/ceis/proto",
	} {
		if _, _, err := parseGoPackage(gp, "d.proto", false); err != nil {
			t.Errorf("%q 在非严格模式下不应报错，得到 %v", gp, err)
		}
	}
}

// TestIsRespExprWithStringReqID 字符串关联号无法与 0 比较，
// 没有 resp_cmd_mask 时不应生成 `pkt.GetX() != 0`（会编译失败）。
func TestIsRespExprWithStringReqID(t *testing.T) {
	str := envelopeConfig{
		Fields:    envelopeFieldMap{Cmd: "command", ReqID: "requestId"},
		ReqIDKind: kindReqIDString,
	}
	if got := isRespExpr(str); got != "false" {
		t.Fatalf("字符串关联号应生成 false，得到 %q", got)
	}

	intID := envelopeConfig{
		Fields:    envelopeFieldMap{Cmd: "command", ReqID: "request_id"},
		ReqIDKind: "int",
	}
	if got := isRespExpr(intID); got != "pkt.GetRequestId() != 0" {
		t.Fatalf("整型关联号应比较 0，得到 %q", got)
	}

	masked := envelopeConfig{
		Fields:      envelopeFieldMap{Cmd: "command", ReqID: "requestId"},
		ReqIDKind:   kindReqIDString,
		RespCmdMask: 0x80,
	}
	if got := isRespExpr(masked); got != "pkt.GetCommand()&0x80 != 0" {
		t.Fatalf("有掩码时应看命令号，得到 %q", got)
	}
}
