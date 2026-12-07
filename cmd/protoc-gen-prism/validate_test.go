package main

import "testing"

func protoWith(cmds ...Command) *Protocol {
	p := &Protocol{
		Source: "test.proto",
		Roles:  []string{"client", "server"},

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
		Command{Name: "Max", Code: 0xFF, Initiator: "client", Group: "session"},
	)
	ok.Framing = "cmd16"
	if err := validate(ok); err != nil {
		t.Fatalf("0xFF 应当合法: %v", err)
	}
}
