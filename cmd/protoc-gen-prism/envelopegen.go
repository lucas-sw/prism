package main

import (
	"fmt"
	"strings"
)

// 本文件生成零反射的信封适配代码。
//
// 输出与框架正交分层对齐：
//
//	<X>HeaderCodec —— 实现 session.HeaderCodec：帧体 ↔ Header + 载荷字节
//
// 消息侧的编解码由既有的 Protocol.Decode/Encode（命令表 switch）承担，
// 二者互不知情，可独立替换。

// renderEnvelopeGen 渲染 apps/<app>/envelope_gen.go。
//
// msgImport 指向消息包，msgPkg 是它的包名（如 grouppb）。
func renderEnvelopeGen(p *Protocol, appPkg, msgImport, msgPkg string) string {
	ec := p.Envelope
	// 与校验期一致的推断：未声明 payload_kind 时按 payload 字段是否存在决定。
	if ec.PayloadKind == "" {
		if ec.Fields.Payload == "" {
			ec.PayloadKind = payloadNone
		} else {
			ec.PayloadKind = payloadBytes
		}
	}

	var b strings.Builder
	b.WriteString(header(appPkg))
	b.WriteString("import (\n")
	fmt.Fprintf(&b, "\t%q\n\n", msgImport)
	b.WriteString("\t\"google.golang.org/protobuf/proto\"\n\n")
	b.WriteString("\t\"github.com/lucas-sw/prism/pkg/session\"\n")
	b.WriteString(")\n\n")

	fmt.Fprintf(&b, "// %sHeaderCodec 把 %s.%s 当作传输头。\n", ec.Message, msgPkg, ec.Message)
	b.WriteString("//\n// 由 prism gen 依据 [envelope] 配置生成。只处理头字段，不认识业务消息类型。\n")
	fmt.Fprintf(&b, "// 载荷形态：%s。\n", ec.PayloadKind)
	fmt.Fprintf(&b, "type %sHeaderCodec struct{}\n\n", ec.Message)

	renderDecodeHeader(&b, ec, msgPkg)
	renderEncodeHeader(&b, ec, msgPkg)
	renderReplyHeader(&b, ec)

	b.WriteString("// envelopeConfigured 表示本 app 启用了自定义信封。\n")
	b.WriteString("const envelopeConfigured = true\n")
	return b.String()
}

// renderDecodeHeader 生成 HeaderCodec.DecodeHeader。
func renderDecodeHeader(b *strings.Builder, ec envelopeConfig, msgPkg string) {
	f := ec.Fields
	b.WriteString("// DecodeHeader 解析头字段并返回载荷字节。\n")
	fmt.Fprintf(b, "func (%sHeaderCodec) DecodeHeader(frame []byte) (session.Header, []byte, error) {\n", ec.Message)
	fmt.Fprintf(b, "\tvar pkt %s.%s\n", msgPkg, ec.Message)
	b.WriteString("\tif err := proto.Unmarshal(frame, &pkt); err != nil {\n")
	b.WriteString("\t\treturn session.Header{}, nil, err\n")
	b.WriteString("\t}\n")
	b.WriteString("\th := session.Header{\n")
	fmt.Fprintf(b, "\t\tCmd:       %s,\n", parseFieldPath(f.Cmd).goAccess("pkt"))
	fmt.Fprintf(b, "\t\tReqID:     %s,\n", parseFieldPath(f.ReqID).goAccess("pkt"))
	fmt.Fprintf(b, "\t\tIsResp:    %s,\n", isRespExpr(ec))
	b.WriteString("\t}\n")
	b.WriteString("\treturn h, " + decodePayloadExpr(ec) + ", nil\n")
	b.WriteString("}\n\n")
}

// decodePayloadExpr 按载荷形态给出「载荷字节」的表达式。
//
// 形态 A：从独立 bytes 字段取载荷，交给命令表 switch 解码。
// 形态 B/C：载荷不是独立字节流，返回 nil；上层从 Packet 自身取用。
func decodePayloadExpr(ec envelopeConfig) string {
	if ec.PayloadKind == payloadBytes {
		return parseFieldPath(ec.Fields.Payload).goAccess("pkt")
	}
	return "nil"
}

// renderEncodeHeader 生成 HeaderCodec.EncodeHeader。
func renderEncodeHeader(b *strings.Builder, ec envelopeConfig, msgPkg string) {
	f := ec.Fields
	b.WriteString("// EncodeHeader 拼回帧体。\n")
	fmt.Fprintf(b, "func (%sHeaderCodec) EncodeHeader(h session.Header, payload []byte) ([]byte, error) {\n", ec.Message)
	fmt.Fprintf(b, "\tpkt := &%s.%s{}\n", msgPkg, ec.Message)
	// 逐字段赋值：嵌套路径需要先保证中间层非 nil。
	initNested(b, ec, msgPkg)
	// 会话层只提供 Cmd/ReqID/IsResp；终端 ID 与状态码由上层 codec 按需填充。
	for _, kv := range []struct{ path, expr string }{
		{parseFieldPath(f.Cmd).goSet("pkt"), "h.Cmd"},
		{parseFieldPath(f.ReqID).goSet("pkt"), "h.ReqID"},
	} {
		fmt.Fprintf(b, "\t%s = %s\n", kv.path, kv.expr)
	}
	if ec.PayloadKind == payloadBytes {
		fmt.Fprintf(b, "\tif len(payload) > 0 {\n\t\t%s = payload\n\t}\n", parseFieldPath(f.Payload).goSet("pkt"))
	}
	b.WriteString("\treturn proto.Marshal(pkt)\n")
	b.WriteString("}\n\n")
}

// renderReplyHeader 生成 HeaderCodec.ReplyHeader。
func renderReplyHeader(b *strings.Builder, ec envelopeConfig) {
	b.WriteString("// ReplyHeader 以请求头为模板构造应答头。\n")
	if ec.RespCmdMask != 0 {
		fmt.Fprintf(b, "//\n// 应答命令号按 req | %#02x 计算（来自 [envelope].resp_cmd_mask）。\n", ec.RespCmdMask)
	}
	fmt.Fprintf(b, "func (%sHeaderCodec) ReplyHeader(req session.Header) session.Header {\n", ec.Message)
	b.WriteString("\treturn session.Header{\n")
	if ec.RespCmdMask != 0 {
		fmt.Fprintf(b, "\t\tCmd:       req.Cmd | %#02x,\n", ec.RespCmdMask)
	} else {
		b.WriteString("\t\tCmd:       req.Cmd,\n")
	}
	b.WriteString("\t\tReqID:     req.ReqID,\n")
	b.WriteString("\t\tIsResp:    true,\n")
	b.WriteString("\t}\n")
	b.WriteString("}\n\n")
}

// isRespExpr 返回判断「是否为响应帧」的表达式。
//
// 配置了 resp_cmd_mask 时：命令号命中掩码位即为响应，与 ReplyHeader 互为逆运算。
// 未配置掩码时无法从命令号推断，退化为「req_id 非零即响应」。
func isRespExpr(ec envelopeConfig) string {
	f := ec.Fields
	if ec.RespCmdMask == 0 {
		return fmt.Sprintf("pkt.Get%s() != 0", goFieldName(f.ReqID))
	}
	return fmt.Sprintf("pkt.Get%s()&%#02x != 0", goFieldName(f.Cmd), ec.RespCmdMask)
}

// renderEnvelopeFallback 在未配置 [envelope] 时生成说明性常量。
func renderEnvelopeFallback(appPkg string) string {
	var b strings.Builder
	b.WriteString(header(appPkg))
	b.WriteString("// 本 app 未配置 [envelope]，运行期使用 session.FlatHeaderCodec。\n")
	b.WriteString("//\n// 如需自定义信封，在 configs 的 toml 中增加 [envelope] 段后重新 prism gen。\n")
	b.WriteString("const envelopeConfigured = false\n")
	return b.String()
}

// initNested 为嵌套路径的中间层生成初始化代码。
//
// 例如 header.cmd 需要先 pkt.Header = &pb.Header{}，
// 否则后续赋值会写入 nil 指针。
func initNested(b *strings.Builder, ec envelopeConfig, msgPkg string) {
	done := map[string]bool{}
	paths := []string{ec.Fields.Cmd, ec.Fields.ReqID, ec.Fields.SrcTermID,
		ec.Fields.DstTermID, ec.Fields.Code}
	if ec.Fields.Payload != "" {
		paths = append(paths, ec.Fields.Payload)
	}
	for _, raw := range paths {
		p := parseFieldPath(raw)
		if len(p.Segments) <= 1 {
			continue
		}
		parent := goFieldName(p.Segments[0])
		if done[parent] {
			continue
		}
		done[parent] = true
		fmt.Fprintf(b, "\tpkt.%s = &%s.%s{}\n", parent, msgPkg, parent)
	}
}
