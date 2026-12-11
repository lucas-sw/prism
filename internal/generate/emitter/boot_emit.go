package emitter

import (
	"path/filepath"
	"strings"

	"github.com/lucas-sw/prism/internal/generate/ir"
)

func (e BootEmitter) emitRun(p *ir.Project, svc ir.Service) ([]byte, error) {
	return e.emitRunFile(p, svc)
}

// customCodecImport 返回自写 codec 的导入路径；未声明时返回空串。
//
// 契约里写 [codec] file = "codec.go"（相对 proto 目录），
// 生成的 boot 包按 internal/pb/<stem> 的同一套规则推导包路径。
func customCodecImport(p *ir.Project, svc ir.Service) string {
	if svc.Codec.Custom == "" {
		return ""
	}
	dir := filepath.Dir(svc.Codec.Custom)
	rel, ok := strings.CutPrefix(dir, svc.ProtoDir)
	if !ok || strings.Contains(rel, "..") {
		return ""
	}
	rel = strings.Trim(strings.TrimPrefix(filepath.ToSlash(rel), "/"), "/")
	// 自写 codec 放在 proto 目录里（与 .proto 同级或其子目录），
	// 导入路径按工程根算：<module>/proto/<group>/[<sub>]。
	rootRel, err := filepath.Rel(p.Root, dir)
	if err != nil || strings.HasPrefix(rootRel, "..") {
		return ""
	}
	pkg := p.Module + "/" + strings.Trim(filepath.ToSlash(rootRel), "/")
	return pkg
}

// emitFrameAdapter 生成 custom 线格式的适配器。
//
// 只做转发：帧边界、头部解析、校验与加解密都在业务文件里。
// 每条连接调用一次工厂，有状态协议（密钥）可创建独立实例。
func emitFrameAdapter(svc ir.Service, importPath string) ([]byte, error) {
	g := goFile("boot")
	custom := g.Use(importPath)
	wirePkg := g.Use("github.com/lucas-sw/prism/pkg/wire")
	g.L("// FrameWire 返回业务自写的线格式工厂（契约 codec = \"custom\"）。")
	g.L("//")
	g.L("// 每条连接调用一次：有状态协议（如协商密钥）在工厂里创建独立实例。")
	g.L("func FrameWire() %s.CodecFactory { return %s.WireCodec() }", wirePkg, custom)
	return g.Bytes()
}

// emitBootEntry 生成 internal/boot/z_boot.go：按契约拉起全部服务。
