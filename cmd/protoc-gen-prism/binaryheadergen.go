package main

import (
	"fmt"
	"strings"
)

// 本文件把 [[envelope.binary_header]] 编译成零反射的头编解码代码。
//
// 生成物实现 session.HeaderCodec：按声明顺序逐字段读写定长头。
// 不依赖 protobuf —— 头是纯二进制布局。

// renderBinaryHeaderGen 渲染二进制头模式的 envelope_gen.go。
func renderBinaryHeaderGen(p *Protocol, appPkg string) string {
	ec := p.Envelope

	var b strings.Builder
	b.WriteString(header(appPkg))
	b.WriteString("import (\n")
	b.WriteString("\t\"encoding/binary\"\n")
	b.WriteString("\t\"fmt\"\n\n")
	b.WriteString("\t\"github.com/lucas-sw/prism/pkg/session\"\n")
	b.WriteString(")\n\n")

	fmt.Fprintf(&b, "// headerLen 是头部的固定字节数（由 [[envelope.binary_header]] 求和）。\n")
	fmt.Fprintf(&b, "const headerLen = %d\n\n", binaryHeaderLen(ec))
	b.WriteString("// BinaryHeaderCodec 按 TOML 声明的布局读写二进制头。\n")
	b.WriteString("//\n// 由 prism gen 生成：纯字节布局，不依赖 protobuf。\n")
	b.WriteString("type BinaryHeaderCodec struct{}\n\n")

	renderBHConstants(&b, ec)
	renderBHDecode(&b, ec)
	renderBHEncode(&b, ec)
	renderBHReply(&b, ec)
	renderCRCHelpers(&b, ec)

	b.WriteString("// envelopeConfigured 表示本 app 启用了二进制信封。\n")
	b.WriteString("const envelopeConfigured = true\n")
	return b.String()
}

// binaryHeaderLen 计算头部总字节数。
func binaryHeaderLen(ec envelopeConfig) int {
	total := 0
	for _, f := range ec.BinaryHeader {
		if f.Type == btBytes {
			total += f.Size
			continue
		}
		total += typeWidth(f.Type)
	}
	return total
}

// renderBHConstants 输出各字段在头内的偏移。
func renderBHConstants(b *strings.Builder, ec envelopeConfig) {
	b.WriteString("// 头内各字段的字节偏移。\nconst (\n")
	off := 0
	for _, f := range ec.BinaryHeader {
		if f.Field == bhReserved {
			off += fieldWidth(f)
			continue
		}
		fmt.Fprintf(b, "\toff%s = %d\n", goFieldName(f.Field), off)
		off += fieldWidth(f)
	}
	b.WriteString(")\n\n")
}

// fieldWidth 返回单个字段占用的字节数。
func fieldWidth(f binaryHeaderField) int {
	if f.Type == btBytes {
		return f.Size
	}
	return typeWidth(f.Type)
}

// order 返回 binary.BigEndian 或 LittleEndian。
func order(ec envelopeConfig) string {
	if ec.Endian == endianLE {
		return "binary.LittleEndian"
	}
	return "binary.BigEndian"
}

// readExpr 生成按宽度读取的表达式。
func readExpr(f binaryHeaderField, orderExpr string) string {
	base := fmt.Sprintf("frame[off%s:]", goFieldName(f.Field))
	switch f.Type {
	case btU8:
		return fmt.Sprintf("uint32(%s[0])", base)
	case btU16:
		return fmt.Sprintf("uint32(%s.Uint16(%s))", orderExpr, base)
	case btU32:
		return fmt.Sprintf("%s.Uint32(%s)", orderExpr, base)
	case btU64:
		return fmt.Sprintf("uint32(%s.Uint64(%s))", orderExpr, base)
	case btI32:
		return fmt.Sprintf("int32(%s.Uint32(%s))", orderExpr, base)
	}
	return "0"
}

// renderBHDecode 生成 DecodeHeader。
func renderBHDecode(b *strings.Builder, ec envelopeConfig) {
	o := order(ec)
	b.WriteString("// DecodeHeader 按声明的布局解析头部。\n")
	b.WriteString("func (BinaryHeaderCodec) DecodeHeader(frame []byte) (session.Header, []byte, error) {\n")
	b.WriteString("\tif len(frame) < headerLen {\n")
	b.WriteString("\t\treturn session.Header{}, nil, fmt.Errorf(\n")
	b.WriteString("\t\t\t\"[prism/session:header] frame too short: got %d bytes, need %d -> Hint: check the [[envelope.binary_header]] layout matches the peer\", len(frame), headerLen)\n")
	b.WriteString("\t}\n\n")

	// magic 校验
	for _, f := range ec.BinaryHeader {
		if f.Field != bhMagic {
			continue
		}
		fmt.Fprintf(b, "\t// 魔数校验\n")
		fmt.Fprintf(b, "\tif got := %s; got != %#x {\n", readExpr(f, o), f.Value)
		b.WriteString("\t\treturn session.Header{}, nil, fmt.Errorf(\n")
		fmt.Fprintf(b, "\t\t\t\"[prism/session:header] bad magic: got %%#x, want %#x -> Hint: the peer is not speaking this protocol\", got, %#x)\n", f.Value, f.Value)
		b.WriteString("\t}\n\n")
	}

	// CRC 校验
	if crc := findField(ec, bhCRC); crc != nil {
		renderCRCCheck(b, ec, crc, o)
	}

	b.WriteString("\tvar h session.Header\n")
	for _, f := range ec.BinaryHeader {
		switch f.Field {
		case bhCmd:
			fmt.Fprintf(b, "\th.Cmd = %s\n", readExpr(f, o))
		case bhReqID:
			fmt.Fprintf(b, "\th.ReqID = %s\n", readExpr(f, o))
		case bhIsResp:
			fmt.Fprintf(b, "\th.IsResp = %s != 0\n", readExpr(f, o))
		case bhSrcTerm:
			fmt.Fprintf(b, "\th.SrcTermID = %s\n", readExpr(f, o))
		case bhDstTerm:
			fmt.Fprintf(b, "\th.DstTermID = %s\n", readExpr(f, o))
		case bhCode:
			if f.Type == btI32 {
				fmt.Fprintf(b, "\th.Code = %s\n", readExpr(f, o))
			} else {
				fmt.Fprintf(b, "\th.Code = int32(%s)\n", readExpr(f, o))
			}
		}
	}
	b.WriteString("\treturn h, frame[headerLen:], nil\n")
	b.WriteString("}\n\n")
}

// renderCRCCheck 生成校验和比对代码。
func renderCRCCheck(b *strings.Builder, ec envelopeConfig, crc *binaryHeaderField, o string) {
	b.WriteString("\t// 校验和\n")
	b.WriteString("\t{\n")
	if crc.Covers == "payload" {
		b.WriteString("\t\twant := " + crcFuncName(crc.Algorithm) + "(frame[headerLen:])\n")
	} else {
		// 覆盖全帧：计算时把校验字段本身视为 0。
		fmt.Fprintf(b, "\t\tbuf := make([]byte, len(frame))\n")
		b.WriteString("\t\tcopy(buf, frame)\n")
		fmt.Fprintf(b, "\t\tfor i := off%s; i < off%s+%d; i++ {\n", goFieldName(crc.Field), goFieldName(crc.Field), fieldWidth(*crc))
		b.WriteString("\t\t\tbuf[i] = 0\n")
		b.WriteString("\t\t}\n")
		b.WriteString("\t\twant := " + crcFuncName(crc.Algorithm) + "(buf)\n")
	}
	fmt.Fprintf(b, "\t\tgot := uint32(%s.Uint%d(frame[off%s:]))\n", o, fieldWidth(*crc)*8, goFieldName(crc.Field))
	b.WriteString("\t\tif got != want {\n")
	b.WriteString("\t\t\treturn session.Header{}, nil, fmt.Errorf(\n")
	b.WriteString("\t\t\t\t\"[prism/session:header] checksum mismatch: got %#x, want %#x -> Hint: frame corrupted in transit\", got, want)\n")
	b.WriteString("\t\t}\n")
	b.WriteString("\t}\n\n")
}

// renderBHEncode 生成 EncodeHeader。
func renderBHEncode(b *strings.Builder, ec envelopeConfig) {
	o := order(ec)
	b.WriteString("// EncodeHeader 按声明的布局写出头部。\n")
	b.WriteString("func (BinaryHeaderCodec) EncodeHeader(h session.Header, payload []byte) ([]byte, error) {\n")
	b.WriteString("\tout := make([]byte, headerLen+len(payload))\n")
	b.WriteString("\tcopy(out[headerLen:], payload)\n\n")

	for _, f := range ec.BinaryHeader {
		name := goFieldName(f.Field)
		switch f.Field {
		case bhMagic:
			fmt.Fprintf(b, "\t%s.PutUint%d(out[off%s:], %#x)\n", o, fieldWidth(f)*8, name, f.Value)
		case bhCmd:
			fmt.Fprintf(b, "\t%s.PutUint%d(out[off%s:], uint%d(h.Cmd))\n", o, fieldWidth(f)*8, name, fieldWidth(f)*8)
		case bhReqID:
			fmt.Fprintf(b, "\t%s.PutUint%d(out[off%s:], uint%d(h.ReqID))\n", o, fieldWidth(f)*8, name, fieldWidth(f)*8)
		case bhSrcTerm:
			fmt.Fprintf(b, "\t%s.PutUint%d(out[off%s:], uint%d(h.SrcTermID))\n", o, fieldWidth(f)*8, name, fieldWidth(f)*8)
		case bhDstTerm:
			fmt.Fprintf(b, "\t%s.PutUint%d(out[off%s:], uint%d(h.DstTermID))\n", o, fieldWidth(f)*8, name, fieldWidth(f)*8)
		case bhCode:
			fmt.Fprintf(b, "\t%s.PutUint%d(out[off%s:], uint%d(h.Code))\n", o, fieldWidth(f)*8, name, fieldWidth(f)*8)
		case bhIsResp:
			b.WriteString("\tif h.IsResp {\n")
			fmt.Fprintf(b, "\t\tout[off%s] = 1\n", name)
			b.WriteString("\t}\n")
		case bhLength:
			fmt.Fprintf(b, "\t%s.PutUint%d(out[off%s:], uint%d(len(payload)))\n", o, fieldWidth(f)*8, name, fieldWidth(f)*8)
		case bhReserved:
			fmt.Fprintf(b, "\t%s.PutUint%d(out[off%s:], %#x)\n", o, fieldWidth(f)*8, name, f.Value)
		}
	}

	// 最后写校验和（需要先填好其他字段，且覆盖范围含头）
	if crc := findField(ec, bhCRC); crc != nil {
		b.WriteString("\n\t// 校验和最后写入\n")
		if crc.Covers == "payload" {
			fmt.Fprintf(b, "\tsum := %s(payload)\n", crcFuncName(crc.Algorithm))
		} else {
			fmt.Fprintf(b, "\tsum := %s(out)\n", crcFuncName(crc.Algorithm))
		}
		fmt.Fprintf(b, "\t%s.PutUint%d(out[off%s:], uint%d(sum))\n", o, fieldWidth(*crc)*8, goFieldName(crc.Field), fieldWidth(*crc)*8)
	}
	b.WriteString("\treturn out, nil\n")
	b.WriteString("}\n\n")
}

// renderBHReply 生成 ReplyHeader。
func renderBHReply(b *strings.Builder, ec envelopeConfig) {
	b.WriteString("// ReplyHeader 以请求头为模板构造应答头。\n")
	if ec.RespCmdMask != 0 {
		fmt.Fprintf(b, "//\n// 应答命令号按 req | %#02x 计算。\n", ec.RespCmdMask)
	}
	b.WriteString("func (BinaryHeaderCodec) ReplyHeader(req session.Header, code int32) session.Header {\n")
	b.WriteString("\treturn session.Header{\n")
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
	b.WriteString("\t}\n")
	b.WriteString("}\n\n")
}

// renderCRCHelpers 生成所需的校验和函数。
func renderCRCHelpers(b *strings.Builder, ec envelopeConfig) {
	crc := findField(ec, bhCRC)
	if crc == nil {
		return
	}
	switch crc.Algorithm {
	case crc16Modbus:
		b.WriteString(crc16ModbusSrc)
	case crc16CCITT:
		b.WriteString(crc16CCITTSrc)
	case crc32IEEE:
		b.WriteString(crc32IEEESrc)
	case sum8:
		b.WriteString(sum8Src)
	}
}

// findField 按逻辑含义查找字段。
func findField(ec envelopeConfig, name string) *binaryHeaderField {
	for i := range ec.BinaryHeader {
		if ec.BinaryHeader[i].Field == name {
			return &ec.BinaryHeader[i]
		}
	}
	return nil
}

// crcFuncName 返回算法对应的函数名。
func crcFuncName(alg string) string {
	switch alg {
	case crc16CCITT:
		return "crc16CCITT"
	case crc32IEEE:
		return "crc32IEEE"
	case sum8:
		return "sum8"
	}
	return "crc16Modbus"
}

const crc16ModbusSrc = `// crc16Modbus 计算 CRC-16/MODBUS（多项式 0xA001，初值 0xFFFF）。
func crc16Modbus(data []byte) uint32 {
	var crc uint16 = 0xFFFF
	for _, b := range data {
		crc ^= uint16(b)
		for i := 0; i < 8; i++ {
			if crc&1 != 0 {
				crc = crc>>1 ^ 0xA001
			} else {
				crc >>= 1
			}
		}
	}
	return uint32(crc)
}

`

const crc16CCITTSrc = `// crc16CCITT 计算 CRC-16/CCITT-FALSE（多项式 0x1021，初值 0xFFFF）。
func crc16CCITT(data []byte) uint32 {
	var crc uint16 = 0xFFFF
	for _, b := range data {
		crc ^= uint16(b) << 8
		for i := 0; i < 8; i++ {
			if crc&0x8000 != 0 {
				crc = crc<<1 ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	return uint32(crc)
}

`

const crc32IEEESrc = `// crc32IEEE 计算 CRC-32/IEEE。
func crc32IEEE(data []byte) uint32 {
	var crc uint32 = 0xFFFFFFFF
	for _, b := range data {
		crc ^= uint32(b)
		for i := 0; i < 8; i++ {
			if crc&1 != 0 {
				crc = crc>>1 ^ 0xEDB88320
			} else {
				crc >>= 1
			}
		}
	}
	return ^crc
}

`

const sum8Src = `// sum8 计算逐字节求和（低 8 位）。
func sum8(data []byte) uint32 {
	var sum uint8
	for _, b := range data {
		sum += b
	}
	return uint32(sum)
}

`
