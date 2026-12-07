package main

import (
	"fmt"
	"strings"
)

// 本文件生成零反射的信封适配器：直接读写业务 pb.Packet 的字段。
//
// 生成物落在 apps/<app>/envelope_gen.go，实现 session.EnvelopeCodec。
// 未配置 [envelope] 时不生成该文件。

// renderEnvelopeGen 渲染 apps/<app>/envelope_gen.go。
//
// protoImport 指向消息包，msgPkg 是它的包名（如 grouppb）。
func renderEnvelopeGen(p *Protocol, appPkg, msgImport, msgPkg string) string {
	ec := p.Envelope
	f := ec.Fields

	var b strings.Builder
	b.WriteString(header(appPkg))
	b.WriteString("import (\n")
	fmt.Fprintf(&b, "\t%q\n\n", msgImport)
	b.WriteString("\t\"google.golang.org/protobuf/proto\"\n\n")
	b.WriteString("\t\"github.com/lucas-sw/prism/pkg/session\"\n")
	b.WriteString(")\n\n")

	fmt.Fprintf(&b, "// %sCodec 是把 %s.%s 当作信封的编解码器。\n", ec.Message, msgPkg, ec.Message)
	b.WriteString("//\n// 由 prism gen 依据 [envelope] 配置生成，零反射、强类型。\n")
	fmt.Fprintf(&b, "type %sCodec struct{}\n\n", ec.Message)

	// Decode
	fmt.Fprintf(&b, "// Decode 把一帧字节解析为 %s 并取出信封字段。\n", ec.Message)
	fmt.Fprintf(&b, "func (%sCodec) Decode(frame []byte) (session.Envelope, error) {\n", ec.Message)
	fmt.Fprintf(&b, "\tvar pkt %s.%s\n", msgPkg, ec.Message)
	b.WriteString("\tif err := proto.Unmarshal(frame, &pkt); err != nil {\n")
	b.WriteString("\t\treturn session.Envelope{}, err\n")
	b.WriteString("\t}\n")
	b.WriteString("\treturn session.Envelope{\n")
	fmt.Fprintf(&b, "\t\tCmd:       pkt.Get%s(),\n", goFieldName(f.Cmd))
	fmt.Fprintf(&b, "\t\tReqID:     pkt.Get%s(),\n", goFieldName(f.ReqID))
	fmt.Fprintf(&b, "\t\tIsResp:    %s,\n", isRespExpr(p))
	fmt.Fprintf(&b, "\t\tSrcTermID: pkt.Get%s(),\n", goFieldName(f.SrcTermID))
	fmt.Fprintf(&b, "\t\tDstTermID: pkt.Get%s(),\n", goFieldName(f.DstTermID))
	fmt.Fprintf(&b, "\t\tCode:      pkt.Get%s(),\n", goFieldName(f.Code))
	fmt.Fprintf(&b, "\t\tPayload:   pkt.Get%s(),\n", goFieldName(f.Payload))
	b.WriteString("\t\tRaw:       &pkt,\n")
	b.WriteString("\t}, nil\n")
	b.WriteString("}\n\n")

	// Encode
	b.WriteString("// Encode 把信封写回业务消息并序列化。\n")
	fmt.Fprintf(&b, "func (%sCodec) Encode(env session.Envelope) ([]byte, error) {\n", ec.Message)
	fmt.Fprintf(&b, "\tpkt := %s.%s{\n", msgPkg, ec.Message)
	fmt.Fprintf(&b, "\t\t%s: env.Cmd,\n", goFieldName(f.Cmd))
	fmt.Fprintf(&b, "\t\t%s: env.ReqID,\n", goFieldName(f.ReqID))
	fmt.Fprintf(&b, "\t\t%s: env.SrcTermID,\n", goFieldName(f.SrcTermID))
	fmt.Fprintf(&b, "\t\t%s: env.DstTermID,\n", goFieldName(f.DstTermID))
	fmt.Fprintf(&b, "\t\t%s: env.Code,\n", goFieldName(f.Code))
	fmt.Fprintf(&b, "\t\t%s: env.Payload,\n", goFieldName(f.Payload))
	b.WriteString("\t}\n")
	b.WriteString("\treturn proto.Marshal(&pkt)\n")
	b.WriteString("}\n\n")

	// BuildReply
	fmt.Fprintf(&b, "// BuildReply 以请求为模板构造应答信封。\n")
	fmt.Fprintf(&b, "//\n// 应答命令号按 req | %#02x 计算（来自 [envelope].resp_cmd_mask）。\n", ec.RespCmdMask)
	fmt.Fprintf(&b, "func (%sCodec) BuildReply(req session.Envelope, payload []byte, code int32) session.Envelope {\n", ec.Message)
	fmt.Fprintf(&b, "\treturn session.Envelope{\n")
	fmt.Fprintf(&b, "\t\tCmd:       req.Cmd | %#02x,\n", ec.RespCmdMask)
	b.WriteString("\t\tReqID:     req.ReqID,\n")
	b.WriteString("\t\tIsResp:    true,\n")
	b.WriteString("\t\tSrcTermID: req.DstTermID,\n")
	b.WriteString("\t\tDstTermID: req.SrcTermID,\n")
	b.WriteString("\t\tCode:      code,\n")
	b.WriteString("\t\tPayload:   payload,\n")
	b.WriteString("\t}\n")
	b.WriteString("}\n")
	return b.String()
}

// isRespExpr 返回判断「是否为响应帧」的表达式。
//
// 配置了 resp_cmd_mask 时：命令号命中掩码位即为响应，与 BuildReply 互为逆运算。
// 未配置掩码时无法从命令号推断，退化为「req_id 非零即响应」。
func isRespExpr(p *Protocol) string {
	f := p.Envelope.Fields
	if p.Envelope.RespCmdMask == 0 {
		return fmt.Sprintf("pkt.Get%s() != 0", goFieldName(f.ReqID))
	}
	return fmt.Sprintf("pkt.Get%s()&%#02x != 0", goFieldName(f.Cmd), p.Envelope.RespCmdMask)
}

// renderEnvelopeFallback 在未配置 [envelope] 时生成说明性常量，
// 让 app_gen.go 能统一引用，无需在模板里做条件分支。
func renderEnvelopeFallback(appPkg string) string {
	var b strings.Builder
	b.WriteString(header(appPkg))
	b.WriteString("// 本 app 未配置 [envelope]，运行期使用 session.DefaultHeaderCodec。\n")
	b.WriteString("//\n// 如需自定义信封，在 configs 的 toml 中增加 [envelope] 段后重新 prism gen。\n")
	b.WriteString("const envelopeConfigured = false\n")
	return b.String()
}
