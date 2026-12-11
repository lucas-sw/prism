package emitter

// 本文件生成 accept/reject 应答辅助函数。

import (
	"strings"

	"github.com/lucas-sw/prism/internal/generate/codec"
	"github.com/lucas-sw/prism/internal/generate/ir"
)

// emitReplyHelpers 生成 handler/z_pb.go：accept / reject 两个统一应答构造。
//
// 约定：契约里有一个名为 Reply 的消息，带枚举字段 result（含 accepted/rejected
// 值）和字符串字段 reason。找不到时不生成文件（不同服务可以有自己的应答形状）。
func emitReplyHelpers(p *ir.Project, svc ir.Service, desc *codec.ProtoDesc) ([]byte, string, bool) {
	if desc == nil {
		return nil, "", false
	}
	for _, m := range desc.Messages {
		if !strings.EqualFold(m.Name, "Reply") {
			continue
		}
		var enumName string
		var hasReason bool
		for _, f := range m.Fields {
			if strings.EqualFold(f.Name, "result") && f.TypeName != "" {
				if i := strings.LastIndex(f.TypeName, "."); i >= 0 {
					enumName = f.TypeName[i+1:]
				} else {
					enumName = f.TypeName
				}
			}
			if strings.EqualFold(f.Name, "reason") {
				hasReason = true
			}
		}
		if enumName == "" || !hasReason {
			return nil, "", false
		}

		g := goFile("handler")
		pb := g.Use(ProtoPkgModule(p, svc.Proto))
		g.L("// accept 构造成功应答；reason 可省略。")
		g.L("func accept(reason ...string) *%s.Reply {", pb)
		g.L("\treturn &%s.Reply{Result: %s.%s_resultAccepted, Reason: firstReason(reason)}", pb, pb, enumName)
		g.L("}")
		g.L("")
		g.L("// reject 构造失败应答；reason 可省略。")
		g.L("func reject(reason ...string) *%s.Reply {", pb)
		g.L("\treturn &%s.Reply{Result: %s.%s_resultRejected, Reason: firstReason(reason)}", pb, pb, enumName)
		g.L("}")
		g.L("")
		g.L("// firstReason 返回第一个原因（可变参数允许省略）。")
		g.L("func firstReason(reasons []string) string {")
		g.L("\tif len(reasons) > 0 {")
		g.L("\t\treturn reasons[0]")
		g.L("\t}")
		g.L("\treturn \"\"")
		g.L("}")
		b, err := g.Bytes()
		if err != nil {
			return nil, "", false
		}
		return b, "z_pb.go", true
	}
	return nil, "", false
}
