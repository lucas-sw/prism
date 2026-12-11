package emitter

// 本文件生成自定义线格式的起步实现。

import (
	"path/filepath"
	"strings"

	"github.com/lucas-sw/prism/internal/generate/ir"
)

func customFrameTemplate(p *ir.Project, svc ir.Service) (Artifact, bool) {
	rel, err := filepath.Rel(p.Root, svc.Codec.Custom)
	if err != nil || strings.HasPrefix(rel, "..") {
		return Artifact{}, false
	}
	pkg := protoStem(svc.Proto)
	// 业务自写的线格式：首次生成、之后归业务，不带头。
	g := goFileUser(pkg)
	wirePkg := g.Use("github.com/lucas-sw/prism/pkg/wire")
	g.Use("encoding/binary")
	g.Use("errors")
	g.Use("fmt")
	g.Use("hash/crc32")
	g.Use("io")

	g.L("// Package %s 是业务自写的线格式实现（契约 codec = \"custom\"）。", pkg)
	g.L("//")
	g.L("// 生成器只调用 WireCodec；帧格式完全由本文件决定。")
	g.L("// prism generate 不会覆盖本文件。")
	g.L("//")
	g.L("// 下面是「魔数 + 长度 + 命令号 + 载荷 + CRC32」的示例布局")
	g.L("// （与 DCPS 帧一致）；换成别的协议只改这两个方法。")
	g.L("")
	g.L("// 帧布局：")
	g.L("//")
	g.L("//\t+--------+--------+-----+---------+----------+")
	g.L("//\t| 0x2323 | len(2) | cmd | payload | crc32(4) |")
	g.L("//\t+--------+--------+-----+---------+----------+")
	g.L("//")
	g.L("// len 是 payload 长度；CRC32 覆盖从魔数到 payload 末尾。")
	g.L("const (")
	g.L("\theadLen = 5")
	g.L("\tcrcLen  = 4")
	g.L(")")
	g.L("")
	g.L("var head = []byte{0x23, 0x23}")
	g.L("")
	g.L("// WireCodec 返回本协议的线格式工厂。")
	g.L("//")
	g.L("// 每条连接调用一次：有状态协议（协商密钥、压缩字典）在工厂里")
	g.L("// 创建独立实例，不要共享全局变量。")
	g.L("func WireCodec() %s.CodecFactory {", wirePkg)
	g.L("\treturn func() %s.Codec { return codec{} }", wirePkg)
	g.L("}")
	g.L("")
	g.L("type codec struct{}")
	g.L("")
	g.L("// ReadFrame 从 r 里读出一整帧。")
	g.L("//")
	g.L("// TCP 下 r 是流；UDP 下 r 只包住一个数据报，两种都由 L1 保证作用域。")
	g.L("func (codec) ReadFrame(r io.Reader) (%s.Frame, error) {", wirePkg)
	g.L("\thdr := make([]byte, headLen)")
	g.L("\tif _, err := io.ReadFull(r, hdr); err != nil {")
	g.L("\t\treturn %s.Frame{}, err", wirePkg)
	g.L("\t}")
	g.L("\tif hdr[0] != head[0] || hdr[1] != head[1] {")
	g.L("\t\treturn %s.Frame{}, %s.BadFrame(errors.New(\"%s: invalid head\"))", wirePkg, wirePkg, pkg)
	g.L("\t}")
	g.L("\tn := int(binary.LittleEndian.Uint16(hdr[2:4]))")
	g.L("\ttail := make([]byte, n+crcLen)")
	g.L("\tif _, err := io.ReadFull(r, tail); err != nil {")
	g.L("\t\treturn %s.Frame{}, err", wirePkg)
	g.L("\t}")
	g.L("\tframe := make([]byte, 0, headLen+n+crcLen)")
	g.L("\tframe = append(frame, hdr...)")
	g.L("\tframe = append(frame, tail...)")
	g.L("\twant := binary.LittleEndian.Uint32(frame[headLen+n:])")
	g.L("\tif got := crc32.ChecksumIEEE(frame[:headLen+n]); got != want {")
	g.L("\t\t// 坏帧只丢这一帧，不断连接。")
	g.L("\t\treturn %s.Frame{}, %s.BadFrame(fmt.Errorf(\"%s: crc mismatch want=%%d got=%%d\", want, got))", wirePkg, wirePkg, pkg)
	g.L("\t}")
	g.L("\treturn %s.Frame{Cmd: uint32(frame[4]), Payload: frame[headLen : headLen+n]}, nil", wirePkg)
	g.L("}")
	g.L("")
	g.L("// WriteFrame 组帧（与 ReadFrame 严格对称）。")
	g.L("func (codec) WriteFrame(w io.Writer, f %s.Frame) error {", wirePkg)
	g.L("\tif len(f.Payload) > 0xFFFF {")
	g.L("\t\treturn errors.New(\"%s: payload too large\")", pkg)
	g.L("\t}")
	g.L("\tout := make([]byte, 0, headLen+len(f.Payload)+crcLen)")
	g.L("\tout = append(out, head...)")
	g.L("\tvar l [2]byte")
	g.L("\tbinary.LittleEndian.PutUint16(l[:], uint16(len(f.Payload)))")
	g.L("\tout = append(out, l[:]...)")
	g.L("\tout = append(out, byte(f.Cmd))")
	g.L("\tout = append(out, f.Payload...)")
	g.L("\tvar c [crcLen]byte")
	g.L("\tbinary.LittleEndian.PutUint32(c[:], crc32.ChecksumIEEE(out))")
	g.L("\tout = append(out, c[:]...)")
	g.L("\t_, err := w.Write(out)")
	g.L("\treturn err")
	g.L("}")
	content, err := g.Bytes()
	if err != nil {
		return Artifact{}, false
	}
	return Artifact{Path: filepath.ToSlash(rel), Content: content}, true
}
