package codec

import (
	"github.com/lucas-sw/prism/internal/generate/codegen"
	"github.com/lucas-sw/prism/internal/generate/ir"
)

// emitTables 生成命令表与配对表（三种定长头驱动共用）。
//
// 只产出「命令号 ↔ 消息名」的映射与 Matcher 所需查询函数，
// 具体的 Wirer / Framer / Envelope 装配由 emitter 层完成。
func emitTables(g *codegen.GoFile, s ir.Service, codecName string) {
	g.L("// 线格式：%s", codecName)
	g.L("")

	g.L("// 命令号常量。")
	g.L("const (")
	for _, r := range s.Routes {
		if r.HasCmd {
			g.L("\tCmd%s uint32 = 0x%02X", ir.GoIdent(r.Name), r.Cmd)
		}
		if r.HasResp {
			g.L("\tCmd%sAns uint32 = 0x%02X", ir.GoIdent(r.Name), r.RespCmd)
		}
	}
	g.L(")")
	g.L("")

	g.L("// messageOf 是命令号 → 消息名。")
	g.L("var messageOf = map[uint32]string{")
	for _, r := range s.Routes {
		if r.HasCmd {
			g.L("\t0x%02X: %q,", r.Cmd, r.Req)
		}
		if r.HasResp {
			g.L("\t0x%02X: %q,", r.RespCmd, r.Resp)
		}
	}
	g.L("}")
	g.L("")

	g.L("// cmdOf 是消息名 → 命令号。")
	g.L("var cmdOf = map[string]uint32{")
	for _, r := range s.Routes {
		if r.HasCmd {
			g.L("\t%q: 0x%02X,", r.Req, r.Cmd)
		}
		if r.HasResp {
			g.L("\t%q: 0x%02X,", r.Resp, r.RespCmd)
		}
	}
	g.L("}")
	g.L("")

	g.L("// replyOf 是请求号 → 应答号（0 表示单向）。")
	g.L("var replyOf = map[uint32]uint32{")
	for _, r := range s.Routes {
		if !r.HasCmd {
			continue
		}
		var resp uint32
		if r.HasResp {
			resp = r.RespCmd
		}
		g.L("\t0x%02X: 0x%02X,", r.Cmd, resp)
	}
	g.L("}")
	g.L("")

	g.L("// requestOf 是应答号 → 请求号。")
	g.L("var requestOf = map[uint32]uint32{")
	for _, r := range s.Routes {
		if r.HasCmd && r.HasResp {
			g.L("\t0x%02X: 0x%02X,", r.RespCmd, r.Cmd)
		}
	}
	g.L("}")
	g.L("")

	g.L("// IsReply 判断该命令号是否是应答。")
	g.L("func IsReply(cmd uint32) bool {")
	g.L("\t_, ok := requestOf[cmd]")
	g.L("\treturn ok")
	g.L("}")
	g.L("")
	g.L("// ReplyOf 返回请求号对应的应答号。")
	g.L("func ReplyOf(reqCmd uint32) (uint32, bool) {")
	g.L("\treply, ok := replyOf[reqCmd]")
	g.L("\treturn reply, ok && reply != 0")
	g.L("}")
	g.L("")
	g.L("// RequestOf 返回应答号对应的请求号。")
	g.L("func RequestOf(replyCmd uint32) (uint32, bool) {")
	g.L("\treq, ok := requestOf[replyCmd]")
	g.L("\treturn req, ok")
	g.L("}")
	g.L("")
	g.L("// IsRequest 判断该命令号是否被声明为请求。")
	g.L("func IsRequest(cmd uint32) bool {")
	g.L("\t_, ok := replyOf[cmd]")
	g.L("\treturn ok")
	g.L("}")
}
