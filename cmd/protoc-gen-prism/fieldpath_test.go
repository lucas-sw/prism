package main

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/types/descriptorpb"
)

// nestedMsgs 构造一份「头嵌套在 Packet 里」的 descriptor：
//
//	message Header { uint32 cmd = 1; uint32 req_id = 2; ... }
//	message Packet { Header header = 1; bytes body = 2; }
func nestedMsgs() map[string]*descriptorpb.DescriptorProto {
	u32 := func(n string, num int32) *descriptorpb.FieldDescriptorProto {
		s := n
		return &descriptorpb.FieldDescriptorProto{
			Name: &s, Number: &num,
			Type: descriptorpb.FieldDescriptorProto_TYPE_UINT32.Enum(),
		}
	}
	i32 := func(n string, num int32) *descriptorpb.FieldDescriptorProto {
		s := n
		return &descriptorpb.FieldDescriptorProto{
			Name: &s, Number: &num,
			Type: descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum(),
		}
	}
	header := &descriptorpb.DescriptorProto{
		Name: strp("Header"),
		Field: []*descriptorpb.FieldDescriptorProto{
			u32("cmd", 1), u32("req_id", 2), u32("src_term_id", 3),
			u32("dst_term_id", 4), i32("code", 5),
		},
	}
	packetName := strp("header")
	packetNum := int32(1)
	typeName := strp(".nested.Header")
	bodyName := strp("body")
	bodyNum := int32(2)
	packet := &descriptorpb.DescriptorProto{
		Name: strp("Packet"),
		Field: []*descriptorpb.FieldDescriptorProto{
			{
				Name: packetName, Number: &packetNum,
				Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
				TypeName: typeName,
			},
			{
				Name: bodyName, Number: &bodyNum,
				Type: descriptorpb.FieldDescriptorProto_TYPE_BYTES.Enum(),
			},
		},
	}
	return map[string]*descriptorpb.DescriptorProto{"Packet": packet, "Header": header}
}

func strp(s string) *string { return &s }

// nestedEnvelope 返回使用嵌套路径的信封配置。
func nestedEnvelope() envelopeConfig {
	return envelopeConfig{
		Message:     "Packet",
		RespCmdMask: 0x80,
		Fields: envelopeFieldMap{
			Cmd: "header.cmd", ReqID: "header.req_id",
			SrcTermID: "header.src_term_id", DstTermID: "header.dst_term_id",
			Code: "header.code", Payload: "body",
		},
	}
}

// TestParseFieldPath 验证路径切分。
func TestParseFieldPath(t *testing.T) {
	cases := map[string][]string{
		"cmd":            {"cmd"},
		"header.req_id":  {"header", "req_id"},
		"a.b.c":          {"a", "b", "c"},
		"header..req_id": {"header", "req_id"}, // 空段被忽略
	}
	for raw, want := range cases {
		got := parseFieldPath(raw).Segments
		if len(got) != len(want) {
			t.Fatalf("%q: 期望 %v，得到 %v", raw, want, got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%q: 期望 %v，得到 %v", raw, want, got)
			}
		}
	}
}

// TestGoAccess 验证生成的访问表达式。
func TestGoAccess(t *testing.T) {
	cases := map[string]string{
		"cmd":           "pkt.GetCmd()",
		"header.req_id": "pkt.GetHeader().GetReqId()",
	}
	for raw, want := range cases {
		if got := parseFieldPath(raw).goAccess("pkt"); got != want {
			t.Errorf("%q: 期望 %q，得到 %q", raw, want, got)
		}
	}
}

// TestResolvePathNested 验证嵌套路径可解析到叶子字段。
func TestResolvePathNested(t *testing.T) {
	msgs := nestedMsgs()
	fd, err := resolvePath("Packet", msgs["Packet"], parseFieldPath("header.req_id"), msgs)
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	if fd.GetName() != "req_id" {
		t.Fatalf("应解析到 req_id，得到 %q", fd.GetName())
	}
}

// TestResolvePathMissing 验证路径不存在时报错。
func TestResolvePathMissing(t *testing.T) {
	msgs := nestedMsgs()
	_, err := resolvePath("Packet", msgs["Packet"], parseFieldPath("header.nope"), msgs)
	if err == nil {
		t.Fatal("不存在应报错")
	}
	assertFormat(t, err, "[gen:envelope]", "不存在字段")
}

// TestResolvePathNonMessage 验证中间段不是 message 时报错。
func TestResolvePathNonMessage(t *testing.T) {
	msgs := nestedMsgs()
	// body 是 bytes，不能继续取子字段
	_, err := resolvePath("Packet", msgs["Packet"], parseFieldPath("body.x"), msgs)
	if err == nil {
		t.Fatal("非 message 中间段应报错")
	}
	assertFormat(t, err, "[gen:envelope]", "不是 message")
}

// TestValidateEnvelopeNestedPath 验证嵌套路径的完整校验通过。
func TestValidateEnvelopeNestedPath(t *testing.T) {
	msgs := nestedMsgs()
	got, err := validateEnvelope(nestedEnvelope(), msgs)
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	if got.PayloadKind != payloadBytes {
		t.Fatalf("应推断为 bytes，得到 %q", got.PayloadKind)
	}
}

// TestValidateEnvelopeNestedWrongType 验证嵌套字段类型不符时报错。
func TestValidateEnvelopeNestedWrongType(t *testing.T) {
	msgs := nestedMsgs()
	ec := nestedEnvelope()
	ec.Fields.Cmd = "header.src_term_id" // 仍是 uint32，合法
	// 改为指向一个 string 字段才不合法；此处用 req_id 改成 string 场景验证
	ec.Fields.Cmd = "header.cmd"
	ec.Fields.SrcTermID = "header.code" // code 是 int32，终端 ID 需要 uint32

	_, err := validateEnvelope(ec, msgs)
	if err == nil {
		t.Fatal("类型不符应报错")
	}
	assertFormat(t, err, "[gen:envelope]", "期望 uint32")
}

// TestRenderNestedAccess 验证生成代码使用嵌套访问且初始化中间层。
func TestRenderNestedAccess(t *testing.T) {
	p := &Protocol{Envelope: nestedEnvelope()}
	src := renderEnvelopeGen(p, "nestedserver", "example.com/x/protocol/nested", "nestedpb")

	for _, want := range []string{
		"pkt.GetHeader().GetCmd()",
		"pkt.GetHeader().GetReqId()",
		"pkt.Header = &nestedpb.Header{}",
		"pkt.Header.Cmd = h.Cmd",
		"pkt.Body = payload",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("生成代码缺少 %q", want)
		}
	}
}
