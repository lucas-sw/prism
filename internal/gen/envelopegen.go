package gen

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

	// 供类型转换使用的包别名（enum 需要 pb.Pkg 前缀）。
	ec.MessagePkg = msgPkg

	var b strings.Builder
	b.WriteString(header(appPkg))
	b.WriteString("import (\n")
	fmt.Fprintf(&b, "\t%q\n\n", msgImport)
	b.WriteString("\t\"google.golang.org/protobuf/proto\"\n\n")
	if ec.Fields.SrcTermID != "" {
		b.WriteString("\t\"strconv\"\n\n")
	}
	// interaction 仅在生成 EnvelopeMetaOf（配置了终端/状态码字段）时需要。
	if ec.Fields.SrcTermID != "" || ec.Fields.DstTermID != "" || ec.Fields.Code != "" {
		b.WriteString("\t\"github.com/lucas-sw/prism/pkg/interaction\"\n")
	}
	b.WriteString("\t\"github.com/lucas-sw/prism/pkg/session\"\n")
	b.WriteString(")\n\n")

	fmt.Fprintf(&b, "// %sHeaderCodec 把 %s.%s 当作传输头。\n", ec.Message, msgPkg, ec.Message)
	b.WriteString("//\n// 由 prism gen 依据 [envelope] 配置生成。只处理头字段，不认识业务消息类型。\n")
	fmt.Fprintf(&b, "// 载荷形态：%s。\n", ec.PayloadKind)
	fmt.Fprintf(&b, "type %sHeaderCodec struct{}\n\n", ec.Message)

	renderDecodeHeader(&b, ec, msgPkg)
	renderEncodeHeader(&b, ec, msgPkg)
	renderReplyHeader(&b, ec)

	renderMetaProvider(&b, ec, msgPkg)

	renderIdentityProvider(&b, ec, msgPkg)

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
	fmt.Fprintf(b, "\t\tCmd:       %s,\n", castToUint32(ec, parseFieldPath(f.Cmd).goAccess("pkt")))
	fmt.Fprintf(b, "\t\t%s\n", reqIDDecodeExpr(ec, "pkt"))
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
	// payload_kind = none：整帧即消息，payload 可能是含业务字段的完整 Packet。
	// 此时复用它，只覆盖会话字段，从而保留终端地址等业务数据。
	// 其他形态的 payload 是业务消息/字节流，不能当作 Packet 解析。
	if ec.PayloadKind == payloadNone {
		b.WriteString("\tif len(payload) > 0 {\n")
		fmt.Fprintf(b, "\t\tvar base %s.%s\n", msgPkg, ec.Message)
		b.WriteString("\t\tif err := proto.Unmarshal(payload, &base); err == nil {\n")
		b.WriteString("\t\t\tpkt = &base\n")
		b.WriteString("\t\t}\n")
		b.WriteString("\t}\n")
	}
	// 会话层只提供 Cmd/ReqID/IsResp；终端 ID 与状态码由上层 codec 按需填充。
	type kvPair struct{ path, expr string }
	pairs := []kvPair{{parseFieldPath(f.Cmd).goSet("pkt"), castFromUint32(ec, "h.Cmd")}}
	if f.ReqID != "" {
		pairs = append(pairs, kvPair{parseFieldPath(f.ReqID).goSet("pkt"), reqIDEncodeExpr(ec)})
	}
	for _, kv := range pairs {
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
		// 没有应答位掩码时只能看关联号：仅当关联号是整型才可能与 0 比较。
		// 字符串关联号（如 DCPS 的 requestId）无法表达「是不是应答」，
		// 此时不生成该字段，由会话层按命令号判断。
		if f.ReqID == "" || reqIDIsString(ec) {
			return "false"
		}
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

// reqIDIsString 判断关联号字段是否为 string 类型。
//
// 由校验期记录的字段类型决定；这里按配置的 payload/path 推断不保险，
// 因此以 Protocol 中缓存的类型为准，缺省视为整型。
func reqIDIsString(ec envelopeConfig) bool { return ec.ReqIDKind == kindReqIDString }

// reqIDDecodeExpr 生成关联号解码赋值。
func reqIDDecodeExpr(ec envelopeConfig, receiver string) string {
	if ec.Fields.ReqID == "" {
		// 未声明关联号：不填，配对退化为「同命令单在途」。
		return "// req_id 未声明：使用默认配对"
	}
	access := parseFieldPath(ec.Fields.ReqID).goAccess(receiver)
	if reqIDIsString(ec) {
		return fmt.Sprintf("ReqIDStr:  %s,", access)
	}
	// 非 uint32 的整型需要显式转换到 session.Header.ReqID 的类型。
	switch ec.ReqIDKind {
	case "int", "int64", "uint64":
		access = fmt.Sprintf("uint32(%s)", access)
	}
	return fmt.Sprintf("ReqID:     %s,", access)
}

// reqIDEncodeExpr 生成关联号编码表达式。
func reqIDEncodeExpr(ec envelopeConfig) string {
	if ec.Fields.ReqID == "" {
		return ""
	}
	if reqIDIsString(ec) {
		return "h.ReqIDStr"
	}
	switch ec.ReqIDKind {
	case "int", "int64":
		return "int64(h.ReqID)"
	case "uint64":
		return "uint64(h.ReqID)"
	}
	return "h.ReqID"
}

// renderMetaProvider 生成业务元信息提取器。
//
// 终端地址、状态码等字段只有 codec 知道在哪，因此由它提供；
// 会话层与装配层都不解释这些字段。
func renderMetaProvider(b *strings.Builder, ec envelopeConfig, msgPkg string) {
	f := ec.Fields
	// 没有终端地址/状态码字段时无从提取，不生成该方法。
	if f.SrcTermID == "" && f.DstTermID == "" && f.Code == "" {
		return
	}
	b.WriteString("// EnvelopeMetaOf 从原始信封中提取业务元信息（终端地址、状态码）。\n")
	b.WriteString("//\n// 由装配层在进入业务处理前调用，业务经 interaction.EnvelopeMetaFrom 读取。\n")
	fmt.Fprintf(b, "func (%sHeaderCodec) EnvelopeMetaOf(cmd, reqID uint32, raw any) (interaction.EnvelopeMeta, bool) {\n", ec.Message)
	fmt.Fprintf(b, "\tpkt, ok := raw.(*%s.%s)\n", msgPkg, ec.Message)
	b.WriteString("\tif !ok {\n\t\treturn interaction.EnvelopeMeta{}, false\n\t}\n")
	b.WriteString("\treturn interaction.EnvelopeMeta{\n")
	b.WriteString("\t\tCmd:   cmd,\n")
	b.WriteString("\t\tReqID: reqID,\n")
	if f.SrcTermID != "" {
		fmt.Fprintf(b, "\t\tSrcTermID: uint32(%s),\n", parseFieldPath(f.SrcTermID).goAccess("pkt"))
	}
	if f.DstTermID != "" {
		fmt.Fprintf(b, "\t\tDstTermID: uint32(%s),\n", parseFieldPath(f.DstTermID).goAccess("pkt"))
	}
	if f.Code != "" {
		fmt.Fprintf(b, "\t\tCode: int32(%s),\n", parseFieldPath(f.Code).goAccess("pkt"))
	}
	b.WriteString("\t}, true\n}\n\n")
}

// renderIdentityProvider 生成从信封取身份的函数。
//
// DCPS 等协议的身份是终端号（在 Packet 外层），不在登录请求里。
// 由 codec 提供提取函数，装配层通过 LoginKeyFrame 使用。
func renderIdentityProvider(b *strings.Builder, ec envelopeConfig, msgPkg string) {
	f := ec.Fields
	if f.SrcTermID == "" {
		return
	}
	b.WriteString("// Identity 从信封中取出对端身份（终端号）。\n")
	b.WriteString("//\n// 供装配层作为 LoginKeyFrame 使用：身份来自信封而非业务消息。\n")
	fmt.Fprintf(b, "func (%sHeaderCodec) Identity(raw any) string {\n", ec.Message)
	fmt.Fprintf(b, "\tpkt, ok := raw.(*%s.%s)\n", msgPkg, ec.Message)
	b.WriteString("\tif !ok {\n\t\treturn \"\"\n\t}\n")
	fmt.Fprintf(b, "\treturn strconv.FormatUint(uint64(%s), 10)\n", parseFieldPath(f.SrcTermID).goAccess("pkt"))
	b.WriteString("}\n\n")
}

// castToUint32 在命令号字段为 enum 或其他整型时插入转换。
func castToUint32(ec envelopeConfig, expr string) string {
	switch ec.CmdKind {
	case "enum", "int32", "uint64", "int64":
		return fmt.Sprintf("uint32(%s)", expr)
	}
	return expr
}

// castFromUint32 在写回命令号时插入到目标类型的转换。
func castFromUint32(ec envelopeConfig, expr string) string {
	switch ec.CmdKind {
	case "enum":
		return fmt.Sprintf("(%s.%s)(%s)", ec.MessagePkg, ec.CmdGoType, expr)
	case "int32":
		return fmt.Sprintf("int32(%s)", expr)
	case "uint64":
		return fmt.Sprintf("uint64(%s)", expr)
	case "int64":
		return fmt.Sprintf("int64(%s)", expr)
	}
	return expr
}
