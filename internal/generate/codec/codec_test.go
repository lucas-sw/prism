package codec_test

import (
	"testing"

	"github.com/lucas-sw/prism/internal/generate/codec"
	"github.com/lucas-sw/prism/internal/generate/ir"
)

// desc 构造一个带 oneof 信封的协议描述。
func desc() *codec.ProtoDesc {
	s := func(name string) *codec.Message {
		return &codec.Message{Name: name, Fields: []codec.Field{{Name: "msg", Number: 2, Type: "STRING"}}}
	}
	return &codec.ProtoDesc{
		Package: "echo",
		Messages: map[string]*codec.Message{
			"PingReq": s("PingReq"),
			"PingAns": s("PingAns"),
			"Packet": {
				Name: "Packet",
				Fields: []codec.Field{
					{Name: "seq", Number: 1, Type: "UINT64"},
					{Name: "ping_req", Number: 2, Type: "message", TypeName: ".echo.PingReq", Oneof: "body"},
					{Name: "ping_ans", Number: 3, Type: "message", TypeName: ".echo.PingAns", Oneof: "body"},
				},
				Oneofs: map[string][]string{"body": {"ping_req", "ping_ans"}},
			},
		},
	}
}

// routes 构造一条命令号已知的路由。
func routes(cmd, resp uint32) []ir.Route {
	return []ir.Route{{
		Name: "Ping", From: ir.RoleClient, Req: "PingReq", Resp: "PingAns",
		Cmd: cmd, HasCmd: true, RespCmd: resp, HasResp: true,
	}}
}

// TestDriversRegistered 验证三个内置驱动均已注册。
func TestDriversRegistered(t *testing.T) {
	names := codec.Names()
	for _, want := range []string{"cmd16", "cmd32", "custom"} {
		found := false
		for _, n := range names {
			if n == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("缺少内置驱动 %q，实际 %v", want, names)
		}
	}
	if _, err := codec.Lookup("nope"); err == nil {
		t.Fatal("未知驱动应报错")
	}
}

// TestCmd16Range 验证 cmd16 只接受 1 字节命令号。
func TestCmd16Range(t *testing.T) {
	d, _ := codec.Lookup("cmd16")
	if err := d.Validate(nil, desc(), routes(0x01, 0x81)); err != nil {
		t.Fatalf("合法命令号不应报错: %v", err)
	}
	if err := d.Validate(nil, desc(), routes(0x100, 0x81)); err == nil {
		t.Fatal("0x100 超出 cmd16 上限，应报错")
	}
}

// TestCmd32Range 验证 cmd32 接受 2 字节命令号。
func TestCmd32Range(t *testing.T) {
	d, _ := codec.Lookup("cmd32")
	if err := d.Validate(nil, desc(), routes(0x1234, 0x1AAA)); err != nil {
		t.Fatalf("2 字节命令号应合法: %v", err)
	}
	if err := d.Validate(nil, desc(), routes(0x10000, 0x1)); err == nil {
		t.Fatal("0x10000 超出 cmd32 上限，应报错")
	}
}

// TestCmdDriversRejectParams 验证 cmd16/cmd32 不接受参数。
func TestCmdDriversRejectParams(t *testing.T) {
	for _, name := range []string{"cmd16", "cmd32"} {
		d, _ := codec.Lookup(name)
		if err := d.Validate(map[string]any{"x": 1}, desc(), routes(1, 2)); err == nil {
			t.Fatalf("%s 带参数应报错", name)
		}
	}
}
