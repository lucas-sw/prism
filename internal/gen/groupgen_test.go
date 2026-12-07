package gen

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/types/descriptorpb"
)

// TestServiceSignatureUsesWholeRequest 验证 service 骨架与 controller 使用同一份请求对象。
//
// 历史问题：service 参数曾按字段拆平并弱化类型（enum→int32、repeated→[]any），
// 与 controller 传入的 req.GetXxx() 真实类型对不上，编译期报 cannot use ... as ...
func TestServiceSignatureUsesWholeRequest(t *testing.T) {
	p := &Protocol{
		PkgName: "devpb",
		Commands: []Command{
			// 空消息：不得生成 "declared and not used: req"
			{Name: "PingReq", Code: 0x01, Group: "task", Initiator: "client", HasReply: true, ResType: "PingRes"},
			// 带 enum / repeated / map 的消息
			{Name: "NotifyReq", Code: 0x11, Group: "task", Initiator: "client", HasReply: true, ResType: "NotifyRes"},
			// 单向命令（无应答）
			{Name: "ReportReq", Code: 0x12, Group: "task", Initiator: "client"},
		},
		Messages: map[string]*descriptorpb.DescriptorProto{},
	}

	in := p.commandsFor("server", "in-request", "task")
	if len(in) != 3 {
		t.Fatalf("入站命令数 = %d，期望 3", len(in))
	}

	svc := renderGroupService(p, "task", in, nil, "example.com/x/protocol/dev")
	for _, want := range []string{
		"func (s *Service) PingReq(ctx context.Context, req *pb.PingReq) (*pb.PingRes, error)",
		"func (s *Service) NotifyReq(ctx context.Context, req *pb.NotifyReq) (*pb.NotifyRes, error)",
		"func (s *Service) ReportReq(ctx context.Context, req *pb.ReportReq) error",
	} {
		if !strings.Contains(svc, want) {
			t.Fatalf("service 缺少签名 %q:\n%s", want, svc)
		}
	}
	// 不应再出现拆字段的痕迹
	for _, bad := range []string{"[]any", "int32)", "GetClientId()"} {
		if strings.Contains(svc, bad) {
			t.Fatalf("service 仍包含拆字段产物 %q:\n%s", bad, svc)
		}
	}

	ctl := renderGroupController(p, "server", "task", in, nil, "example.com/x/apps/dev", "example.com/x/protocol/dev")
	if !strings.Contains(ctl, "c.svc.PingReq(ctx.Ctx(), req)") {
		t.Fatalf("空消息 controller 应直接透传 req:\n%s", ctl)
	}
	if !strings.Contains(ctl, "c.svc.NotifyReq(ctx.Ctx(), req)") ||
		!strings.Contains(ctl, "c.svc.ReportReq(ctx.Ctx(), req)") {
		t.Fatalf("controller 应整对象透传:\n%s", ctl)
	}
	if strings.Contains(ctl, "req.Get") {
		t.Fatalf("controller 不应再拆字段:\n%s", ctl)
	}
}

// TestFieldGoType 覆盖四种历史故障字段的 Go 类型映射。
func TestFieldGoType(t *testing.T) {
	cases := []struct {
		name string
		in   FieldInfo
		want string
	}{
		{"标量", FieldInfo{Type: "string"}, "string"},
		{"枚举", FieldInfo{Type: "enum", TypeName: "dev.Phase"}, "Phase"},
		{"repeated 枚举", FieldInfo{Type: "enum", TypeName: "dev.Phase", Repeated: true}, "[]Phase"},
		{"消息", FieldInfo{Type: "message", TypeName: "dev.Task"}, "*Task"},
		{"repeated 消息", FieldInfo{Type: "message", TypeName: "dev.Task", Repeated: true}, "[]*Task"},
	}
	for _, c := range cases {
		if got := fieldGoType(c.in); got != c.want {
			t.Errorf("%s: fieldGoType = %q，期望 %q", c.name, got, c.want)
		}
	}
}

// TestMapFieldType 验证 map 字段被识别为 map<K,V> 而不是 repeated 合成消息。
func TestMapFieldType(t *testing.T) {
	entry := &descriptorpb.DescriptorProto{
		Name: strPtr("ParamsEntry"),
		Options: &descriptorpb.MessageOptions{
			MapEntry: boolPtr(true),
		},
		Field: []*descriptorpb.FieldDescriptorProto{
			{Name: strPtr("key"), Number: int32Ptr(1), Type: typePtr(descriptorpb.FieldDescriptorProto_TYPE_STRING)},
			{Name: strPtr("value"), Number: int32Ptr(2), Type: typePtr(descriptorpb.FieldDescriptorProto_TYPE_STRING)},
		},
	}
	md := &descriptorpb.DescriptorProto{
		Name:       strPtr("NotifyReq"),
		NestedType: []*descriptorpb.DescriptorProto{entry},
		Field: []*descriptorpb.FieldDescriptorProto{
			{
				Name: strPtr("params"), Number: int32Ptr(1),
				Label:    labelPtr(descriptorpb.FieldDescriptorProto_LABEL_REPEATED),
				Type:     typePtr(descriptorpb.FieldDescriptorProto_TYPE_MESSAGE),
				TypeName: strPtr(".dev.NotifyReq.ParamsEntry"),
			},
		},
	}
	// 键必须是 descriptor 全名（含 package 前缀）：.dev.NotifyReq.ParamsEntry
	entries := map[string]*descriptorpb.DescriptorProto{"dev.NotifyReq.ParamsEntry": entry}
	fields := fieldsOf(md, nil, entries)
	t.Logf("field: type=%q goType=%q", fields[0].Type, fields[0].GoType)
	if len(fields) != 1 {
		t.Fatalf("字段数 = %d", len(fields))
	}
	if fields[0].Type != "map" || fields[0].GoType != "map[string]string" {
		t.Fatalf("map 字段映射错误: type=%q goType=%q", fields[0].Type, fields[0].GoType)
	}
}

// TestCollectMapEntriesNested 验证嵌套消息里的 map_entry 能被索引到。
func TestCollectMapEntriesNested(t *testing.T) {
	entry := &descriptorpb.DescriptorProto{
		Name:    strPtr("ParamsEntry"),
		Options: &descriptorpb.MessageOptions{MapEntry: boolPtr(true)},
	}
	parent := &descriptorpb.DescriptorProto{
		Name:       strPtr("NotifyReq"),
		NestedType: []*descriptorpb.DescriptorProto{entry},
	}
	out := map[string]*descriptorpb.DescriptorProto{}
	collectMapEntries("", parent, out)
	if _, ok := out["NotifyReq.ParamsEntry"]; !ok {
		t.Fatalf("未收集到嵌套 map_entry，得到 %v", keysOf(out))
	}
}

func keysOf(m map[string]*descriptorpb.DescriptorProto) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }
func int32Ptr(i int32) *int32 { return &i }
func labelPtr(l descriptorpb.FieldDescriptorProto_Label) *descriptorpb.FieldDescriptorProto_Label {
	return &l
}
func typePtr(t descriptorpb.FieldDescriptorProto_Type) *descriptorpb.FieldDescriptorProto_Type {
	return &t
}
