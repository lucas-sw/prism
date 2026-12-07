package main

import (
	"fmt"
	"strings"
)

// 本文件生成传输外壳的构造代码，供装配层取用。
//
// 生成物落在 apps/<app>/transport_gen.go，暴露：
//   Transport() pnet.Transport   底层传输（TCP 或 UDP）
//   Wirer()     pnet.Wirer       外壳（长度前缀 / 数据报 + 首尾标记）
//   Framer()    pframe.Framer    命令号定位方式

// renderTransportGen 渲染 apps/<app>/transport_gen.go。
func renderTransportGen(p *Protocol, appPkg string) string {
	tc := p.Transport

	var b strings.Builder
	b.WriteString(header(appPkg))
	b.WriteString("import (\n")
	b.WriteString("\tpframe \"github.com/lucas-sw/prism/pkg/frame\"\n")
	b.WriteString("\tpnet \"github.com/lucas-sw/prism/pkg/net\"\n")
	b.WriteString(")\n\n")

	// Transport
	b.WriteString("// Transport 返回底层传输实现。\n")
	b.WriteString("func Transport() pnet.Transport {\n")
	if tc.Kind == transportUDP {
		b.WriteString("\treturn pnet.UDP{}\n")
	} else {
		b.WriteString("\treturn pnet.TCP{}\n")
	}
	b.WriteString("}\n\n")

	// Wirer
	b.WriteString("// Wirer 返回传输外壳（分帧边界与首尾标记）。\n")
	b.WriteString("func Wirer() pnet.Wirer {\n")
	switch {
	case tc.Kind == transportUDP:
		fmt.Fprintf(&b, "\treturn pnet.DatagramWirer{\n")
		renderBytesField(&b, "Magic", tc.Magic)
		renderBytesField(&b, "Tail", tc.Tail)
		fmt.Fprintf(&b, "\t\tStrip: %v,\n", tc.Strip)
		b.WriteString("\t}\n")
	case len(tc.Magic) > 0 || len(tc.Tail) > 0:
		// TCP + 首尾标记：用长度前缀 + 标记校验的组合。
		b.WriteString("\t// TCP 上仍为流式，边界由长度前缀给出；首尾标记暂不参与切分。\n")
		b.WriteString("\treturn pnet.LengthPrefixWirer{}\n")
	default:
		b.WriteString("\treturn pnet.LengthPrefixWirer{}\n")
	}
	b.WriteString("}\n\n")

	// Framer
	b.WriteString("// Framer 返回命令号定位方式。\n")
	b.WriteString("//\n// cmd_in_protobuf 时整帧即消息，命令号由信封 codec 解析，\n")
	b.WriteString("// 此处返回的 Framer 不做字节层面的切分（由 Peer 的信封路径接管）。\n")
	b.WriteString("func Framer() pframe.Framer {\n")
	if tc.CmdInProtobuf {
		b.WriteString("\treturn pframe.WholeBodyFramer{}\n")
	} else {
		b.WriteString("\treturn pframe.CmdPrefixFramer{}\n")
	}
	b.WriteString("}\n")
	return b.String()
}

// renderBytesField 生成 []byte 字面量字段。
func renderBytesField(b *strings.Builder, name string, data []byte) {
	if len(data) == 0 {
		return
	}
	fmt.Fprintf(b, "\t\t%s: []byte{", name)
	for i, v := range data {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(b, "%#02x", v)
	}
	b.WriteString("},\n")
}
