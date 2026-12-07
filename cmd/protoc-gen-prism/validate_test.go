package main

import (
	"strings"
	"testing"
	"time"
)

func protoWith(cmds ...Command) *Protocol {
	p := &Protocol{
		Source: "test.proto",
		Roles:  []string{"client", "server"},
		// 测试基准用 proto3（descriptor 中 syntax 为空表示 proto2）。
		Syntax: "proto3",

		PkgName:  "testv1",
		PkgPath:  "github.com/lucas-sw/prism/internal/pb/testv1",
		Commands: cmds,
	}
	for i := range p.Commands {
		c := &p.Commands[i]
		if c.IsReply {
			if req := p.findByCode(c.ReplyOf); req != nil {
				req.ResType = c.Name
				req.HasReply = true
			}
		}
	}
	return p
}

func (p *Protocol) findByCode(code uint32) *Command {
	for i := range p.Commands {
		if p.Commands[i].Code == code {
			return &p.Commands[i]
		}
	}
	return nil
}

func TestValidateDuplicateCode(t *testing.T) {
	p := protoWith(
		Command{Name: "A", Code: 0x01, Initiator: "client", Group: "g"},
		Command{Name: "B", Code: 0x01, Initiator: "server", Group: "g"},
	)
	if err := validate(p); err == nil {
		t.Fatal("expected duplicate code error")
	}
}

func TestValidateNoReplyWithReply(t *testing.T) {
	p := protoWith(
		Command{Name: "Report", Code: 0x06, Initiator: "client", Group: "g", NoReply: true},
		Command{Name: "ReportAns", Code: 0x86, Initiator: "server", Group: "g", IsReply: true, ReplyOf: 0x06},
	)
	if err := validate(p); err == nil {
		t.Fatal("expected no_reply conflict")
	}
}

func TestValidateGroupDirectionConflict(t *testing.T) {
	p := protoWith(
		Command{Name: "Req", Code: 0x10, Initiator: "client", Group: "g"},
		// 应答与被应答命令同发起方 → 方向矛盾
		Command{Name: "Ans", Code: 0x90, Initiator: "client", Group: "g", IsReply: true, ReplyOf: 0x10},
	)
	if err := validate(p); err == nil {
		t.Fatal("expected group direction conflict")
	}
}

func TestValidateOK(t *testing.T) {
	p := protoWith(
		Command{Name: "LoginReq", Code: 0x00, Initiator: "client", Group: "session", Bind: "deviceSN"},
		Command{Name: "LoginAns", Code: 0x80, Initiator: "server", Group: "session", IsReply: true, ReplyOf: 0x00},
	)
	if err := validate(p); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// TestValidateCodeExceedsCmd16 验证命令号超过 1 字节会在生成期被拦住。
// cmd16 分帧写线上用 byte(cmd)，0x100 会静默截断成 0x00，必须在生成期报错。
func TestValidateCodeExceedsCmd16(t *testing.T) {
	p := protoWith(
		Command{Name: "TooBig", Code: 0x100, Initiator: "client", Group: "session"},
	)
	p.Framing = "cmd16"
	if err := validate(p); err == nil {
		t.Fatal("expected code range error for 0x100")
	}

	ok := protoWith(
		Command{Name: "Max", Code: 0xFF, Initiator: "client", Group: "session", Bind: "client_id"},
	)
	ok.Framing = "cmd16"
	if err := validate(ok); err != nil {
		t.Fatalf("0xFF 应当合法: %v", err)
	}
}

// TestValidateMinimalUnit 验证「最小运行单元」规范：
// server 端必须恰好一条由 client 发起的 bind 命令。
func TestValidateMinimalUnit(t *testing.T) {
	serverProtocol := func(cmds ...Command) *Protocol {
		p := protoWith(cmds...)
		p.Source = "echo.proto"
		return p
	}

	t.Run("server 无 bind 报错", func(t *testing.T) {
		p := serverProtocol(
			Command{Name: "EchoReq", Code: 0x10, Initiator: "client", Group: "telemetry"},
			Command{Name: "EchoAns", Code: 0x90, Initiator: "server", Group: "telemetry", IsReply: true, ReplyOf: 0x10},
		)
		err := validate(p)
		if err == nil || !strings.Contains(err.Error(), "minimal-unit") {
			t.Fatalf("应报 minimal-unit 错误，得到 %v", err)
		}
		if !strings.Contains(err.Error(), "Hint:") {
			t.Fatalf("错误应包含 Hint: %v", err)
		}
	})

	t.Run("server 有 bind 通过", func(t *testing.T) {
		p := serverProtocol(
			Command{Name: "LoginReq", Code: 0x01, Initiator: "client", Group: "session", Bind: "client_id"},
			Command{Name: "LoginAns", Code: 0x81, Initiator: "server", Group: "session", IsReply: true, ReplyOf: 0x01},
		)
		if err := validate(p); err != nil {
			t.Fatalf("不应报错: %v", err)
		}
	})

	t.Run("两条 bind 报错", func(t *testing.T) {
		p := serverProtocol(
			Command{Name: "LoginReq", Code: 0x01, Initiator: "client", Group: "session", Bind: "client_id"},
			Command{Name: "LoginAns", Code: 0x81, Initiator: "server", Group: "session", IsReply: true, ReplyOf: 0x01},
			Command{Name: "AuthReq", Code: 0x02, Initiator: "client", Group: "session", Bind: "token"},
			Command{Name: "AuthAns", Code: 0x82, Initiator: "server", Group: "session", IsReply: true, ReplyOf: 0x02},
		)
		if err := validate(p); err == nil || !strings.Contains(err.Error(), "只保留一条") {
			t.Fatalf("应报多条 bind 错误，得到 %v", err)
		}
	})

	t.Run("bind 由 server 发起报错", func(t *testing.T) {
		p := serverProtocol(
			Command{Name: "LoginReq", Code: 0x01, Initiator: "server", Group: "session", Bind: "client_id"},
		)
		if err := validate(p); err == nil || !strings.Contains(err.Error(), "只能由 client 发起") {
			t.Fatalf("应报 initiator 错误，得到 %v", err)
		}
	})

	t.Run("client-only 协议不需要 bind", func(t *testing.T) {
		p := protoWith(
			Command{Name: "EchoReq", Code: 0x10, Initiator: "client", Group: "telemetry"},
		)
		p.Roles = []string{"client"}
		if err := validate(p); err != nil {
			t.Fatalf("client-only 不应要求 bind: %v", err)
		}
	})
}

// TestValidatePeriodicRequiresClientInitiator 验证周期任务只能由 client 发起。
// 生成期只在 role == "client" 时装配周期任务，写在 server 发起的命令上会静默失效。
func TestValidatePeriodicRequiresClientInitiator(t *testing.T) {
	p := protoWith(
		Command{Name: "HeartbeatReq", Code: 0x02, Initiator: "server", Group: "session", Periodic: time.Second},
	)
	p.Roles = []string{"client"}
	err := validate(p)
	if err == nil || !strings.Contains(err.Error(), "periodic") {
		t.Fatalf("server 发起 + periodic 应报错，得到 %v", err)
	}
	if !strings.Contains(err.Error(), "Hint:") {
		t.Fatalf("错误应包含 Hint: %v", err)
	}

	ok := protoWith(
		Command{Name: "HeartbeatReq", Code: 0x02, Initiator: "client", Group: "session", Periodic: time.Second},
	)
	ok.Roles = []string{"client"}
	if err := validate(ok); err != nil {
		t.Fatalf("client 发起 + periodic 应通过: %v", err)
	}
}

// TestRequireProto3 验证只接受 proto3（语义互斥，非版本下限）。
// 注意 proto2 的 descriptor 不写 syntax 字段，空值必须视为 proto2。
func TestProtoSyntaxMin(t *testing.T) {
	for _, syntax := range []string{"proto3"} {
		if err := requireProto3(syntax); err != nil {
			t.Fatalf("%q 应被接受: %v", syntax, err)
		}
	}
	for _, syntax := range []string{"", "proto2", "proto4"} {
		err := requireProto3(syntax)
		if err == nil {
			t.Fatalf("%q 应被拒绝", syntax)
		}
		if !strings.Contains(err.Error(), "Hint:") {
			t.Fatalf("%q 的错误应含 Hint: %v", syntax, err)
		}
	}
}

// TestValidateRejectsProto2 验证 proto2 协议在 validate 阶段被拦下。
func TestValidateRejectsProto2(t *testing.T) {
	p := protoWith(
		Command{Name: "LoginReq", Code: 0x01, Initiator: "client", Group: "session", Bind: "client_id"},
	)
	p.Roles = []string{"server"}
	p.Syntax = "proto2"
	if err := validate(p); err == nil || !strings.Contains(err.Error(), "proto2") {
		t.Fatalf("proto2 应被拒绝，得到 %v", err)
	}

	p.Syntax = "proto3"
	if err := validate(p); err != nil {
		t.Fatalf("proto3 应通过: %v", err)
	}
}

// TestUnknownKeysSuggestion 验证未知键报错会给出就近拼写建议。
func TestUnknownKeysSuggestion(t *testing.T) {
	err := unknownKeysError("device.toml", []string{"prism.frameing", "command.req_cmdd", "totally_unrelated_xyz"})
	if err == nil {
		t.Fatal("应返回错误")
	}
	msg := err.Error()
	if !strings.Contains(msg, "是否想写 prism.framing") {
		t.Fatalf("应建议 prism.framing，得到: %s", msg)
	}
	if !strings.Contains(msg, "是否想写 command.req_cmd") {
		t.Fatalf("应建议 command.req_cmd，得到: %s", msg)
	}
	if !strings.Contains(msg, "Hint:") {
		t.Fatalf("应包含 Hint: %s", msg)
	}
	if strings.Contains(msg, "totally_unrelated_xyz（") {
		t.Fatalf("无关键不应给出错误建议: %s", msg)
	}
}

// TestEditDistance 验证编辑距离实现。
func TestEditDistance(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"framing", "framing", 0},
		{"frameing", "framing", 1},
		{"req_cmdd", "req_cmd", 1},
		{"abc", "xyz", 3},
	}
	for _, c := range cases {
		if got := editDistance(c.a, c.b); got != c.want {
			t.Fatalf("editDistance(%q,%q)=%d，期望 %d", c.a, c.b, got, c.want)
		}
	}
}
