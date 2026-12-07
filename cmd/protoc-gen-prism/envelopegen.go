package main

import (
	"fmt"
	"strings"
)

// 本文件生成零反射的信封适配器：直接读写业务 pb.Packet 的字段。
//
// 生成物落在 apps/<app>/envelope_gen.go，实现 session.EnvelopeCodec。
// 未配置 [envelope] 时不生成真实 codec，只写一个说明性常量。

// renderEnvelopeGen 渲染 apps/<app>/envelope_gen.go。
//
// msgImport 指向消息包，msgPkg 是它的包名（如 grouppb）。
func renderEnvelopeGen(p *Protocol, appPkg, msgImport, msgPkg string) string {
	ec := p.Envelope

	var b strings.Builder
	b.WriteString(header(appPkg))
	b.WriteString("import (\n")
	fmt.Fprintf(&b, "\t%q\n\n", msgImport)
	b.WriteString("\t\"google.golang.org/protobuf/proto\"\n\n")
	b.WriteString("\t\"github.com/lucas-sw/prism/pkg/session\"\n")
	b.WriteString(")\n\n")

	fmt.Fprintf(&b, "// %sCodec 是把 %s.%s 当作信封的编解码器。\n", ec.Message, msgPkg, ec.Message)
	b.WriteString("//\n// 由 prism gen 依据 [envelope] 配置生成，零反射、强类型。\n")
	fmt.Fprintf(&b, "// 载荷形态：%s。\n", ec.PayloadKind)
	fmt.Fprintf(&b, "type %sCodec struct{}\n\n", ec.Message)

	renderDecode(&b, ec, msgPkg)
	renderEncode(&b, ec, msgPkg)
	renderBuildReply(&b, ec)

	if ec.PayloadKind == payloadOneof {
		b.WriteString("// oneofBody 把 oneof 分支值转成 proto.Message。\n")
		b.WriteString("//\n// oneof 的 Get 返回接口类型，未命中任何分支时为 nil。\n")
		b.WriteString("func oneofBody(v any) session.EnvelopeBody {\n")
		b.WriteString("\tif m, ok := v.(proto.Message); ok {\n")
		b.WriteString("\t\treturn session.EnvelopeBody{Msg: m}\n")
		b.WriteString("\t}\n")
		b.WriteString("\treturn session.EnvelopeBody{}\n")
		b.WriteString("}\n\n")
	}

	b.WriteString("// envelopeConfigured 表示本 app 启用了自定义信封。\n")
	b.WriteString("const envelopeConfigured = true\n")
	return b.String()
}

// renderDecode 按载荷形态生成 Decode。
func renderDecode(b *strings.Builder, ec envelopeConfig, msgPkg string) {
	f := ec.Fields
	fmt.Fprintf(b, "// Decode 把一帧字节解析为 %s 并取出信封字段。\n", ec.Message)
	fmt.Fprintf(b, "func (%sCodec) Decode(frame []byte) (session.Envelope, error) {\n", ec.Message)
	fmt.Fprintf(b, "\tvar pkt %s.%s\n", msgPkg, ec.Message)
	b.WriteString("\tif err := proto.Unmarshal(frame, &pkt); err != nil {\n")
	b.WriteString("\t\treturn session.Envelope{}, err\n")
	b.WriteString("\t}\n")
	b.WriteString("\treturn session.Envelope{\n")
	fmt.Fprintf(b, "\t\tCmd:       pkt.Get%s(),\n", goFieldName(f.Cmd))
	fmt.Fprintf(b, "\t\tReqID:     pkt.Get%s(),\n", goFieldName(f.ReqID))
	fmt.Fprintf(b, "\t\tIsResp:    %s,\n", isRespExpr(ec))
	fmt.Fprintf(b, "\t\tSrcTermID: pkt.Get%s(),\n", goFieldName(f.SrcTermID))
	fmt.Fprintf(b, "\t\tDstTermID: pkt.Get%s(),\n", goFieldName(f.DstTermID))
	fmt.Fprintf(b, "\t\tCode:      pkt.Get%s(),\n", goFieldName(f.Code))
	b.WriteString("\t\tBody: " + decodeBodyExpr(ec) + ",\n")
	b.WriteString("\t\tRaw:       &pkt,\n")
	b.WriteString("\t}, nil\n")
	b.WriteString("}\n\n")
}

// decodeBodyExpr 按载荷形态给出 Body 的构造表达式。
func decodeBodyExpr(ec envelopeConfig) string {
	f := ec.Fields
	switch ec.PayloadKind {
	case payloadBytes:
		// 形态 A：交给调用方按 Cmd 查表反序列化。
		return fmt.Sprintf("session.EnvelopeBody{Raw: pkt.Get%s()}", goFieldName(f.Payload))
	case payloadMessage:
		// 形态 B（具体消息字段）：直接交付。
		return fmt.Sprintf("session.EnvelopeBody{Msg: pkt.Get%s()}", goFieldName(f.Payload))
	case payloadOneof:
		// 形态 B（oneof）：GetXxx 返回 oneof 接口，需断言成 proto.Message。
		// 未命中任何分支时类型断言失败，此时 Body 为零值（视为空载荷）。
		return fmt.Sprintf("oneofBody(pkt.Get%s())", goFieldName(f.Payload))
	}
	// 形态 C：整条信封即业务消息。
	return "session.EnvelopeBody{Msg: &pkt}"
}

// renderEncode 按载荷形态生成 Encode。
func renderEncode(b *strings.Builder, ec envelopeConfig, msgPkg string) {
	f := ec.Fields
	b.WriteString("// Encode 把信封写回业务消息并序列化。\n")
	fmt.Fprintf(b, "func (%sCodec) Encode(env session.Envelope) ([]byte, error) {\n", ec.Message)
	fmt.Fprintf(b, "\tpkt := %s.%s{\n", msgPkg, ec.Message)
	fmt.Fprintf(b, "\t\t%s: env.Cmd,\n", goFieldName(f.Cmd))
	fmt.Fprintf(b, "\t\t%s: env.ReqID,\n", goFieldName(f.ReqID))
	fmt.Fprintf(b, "\t\t%s: env.SrcTermID,\n", goFieldName(f.SrcTermID))
	fmt.Fprintf(b, "\t\t%s: env.DstTermID,\n", goFieldName(f.DstTermID))
	fmt.Fprintf(b, "\t\t%s: env.Code,\n", goFieldName(f.Code))
	b.WriteString("\t}\n")

	switch ec.PayloadKind {
	case payloadBytes:
		fmt.Fprintf(b, "\tpkt.%s = env.Body.Raw\n", goFieldName(f.Payload))
	case payloadMessage, payloadOneof:
		b.WriteString("\t// 载荷是具体消息：由业务层把消息放进 Packet 的字段/oneof 分支后再编码。\n")
	}
	b.WriteString("\treturn proto.Marshal(&pkt)\n")
	b.WriteString("}\n\n")
}

// renderBuildReply 生成应答构造。
func renderBuildReply(b *strings.Builder, ec envelopeConfig) {
	b.WriteString("// BuildReply 以请求为模板构造应答信封。\n")
	if ec.RespCmdMask != 0 {
		fmt.Fprintf(b, "//\n// 应答命令号按 req | %#02x 计算（来自 [envelope].resp_cmd_mask）。\n", ec.RespCmdMask)
	}
	fmt.Fprintf(b, "func (%sCodec) BuildReply(req session.Envelope, payload []byte, code int32) session.Envelope {\n", ec.Message)
	b.WriteString("\treturn session.Envelope{\n")
	if ec.RespCmdMask != 0 {
		fmt.Fprintf(b, "\t\tCmd:       req.Cmd | %#02x,\n", ec.RespCmdMask)
	} else {
		b.WriteString("\t\tCmd:       req.Cmd,\n")
	}
	b.WriteString("\t\tReqID:     req.ReqID,\n")
	b.WriteString("\t\tIsResp:    true,\n")
	b.WriteString("\t\tSrcTermID: req.DstTermID,\n")
	b.WriteString("\t\tDstTermID: req.SrcTermID,\n")
	b.WriteString("\t\tCode:      code,\n")
	switch ec.PayloadKind {
	case payloadNone:
		b.WriteString("\t\t// payload_kind = none：应答载荷即整条消息，由业务层填充。\n")
	default:
		b.WriteString("\t\tBody:      session.EnvelopeBody{Raw: payload},\n")
	}
	b.WriteString("\t}\n")
	b.WriteString("}\n\n")
}

// isRespExpr 返回判断「是否为响应帧」的表达式。
//
// 配置了 resp_cmd_mask 时：命令号命中掩码位即为响应，与 BuildReply 互为逆运算。
// 未配置掩码时无法从命令号推断，退化为「req_id 非零即响应」。
func isRespExpr(ec envelopeConfig) string {
	f := ec.Fields
	if ec.RespCmdMask == 0 {
		return fmt.Sprintf("pkt.Get%s() != 0", goFieldName(f.ReqID))
	}
	return fmt.Sprintf("pkt.Get%s()&%#02x != 0", goFieldName(f.Cmd), ec.RespCmdMask)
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
