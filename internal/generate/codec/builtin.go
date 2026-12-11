package codec

import (
	"fmt"

	"github.com/lucas-sw/prism/internal/generate/codegen"
	"github.com/lucas-sw/prism/internal/generate/ir"
)

// 本文件实现内置驱动：cmd16 / cmd32（都是 LenCmdCodec 的预设）。

// Cmd16 是经典轻量头：帧体 [1B cmd][proto]。
type Cmd16 struct{}

// Name 实现 Driver。
func (Cmd16) Name() string { return "cmd16" }

// Validate 实现 Driver。
func (Cmd16) Validate(opts map[string]any, desc *ProtoDesc, routes []ir.Route) error {
	if len(opts) > 0 {
		return fmt.Errorf("[codec:cmd16] 该驱动不接受 [codec] 参数，收到 %v", opts)
	}
	for _, r := range routes {
		if r.HasCmd && r.Cmd > 0xFF {
			return fmt.Errorf("[codec:cmd16] 路由 %s 的 req_cmd 0x%X 超出 1 字节上限", r.Name, r.Cmd)
		}
		if r.HasResp && r.RespCmd > 0xFF {
			return fmt.Errorf("[codec:cmd16] 路由 %s 的 resp_cmd 0x%X 超出 1 字节上限", r.Name, r.RespCmd)
		}
	}
	return nil
}

// Emit 实现 Driver。
func (Cmd16) Emit(g *codegen.GoFile, s ir.Service) error {
	emitTables(g, s, "cmd16")
	return nil
}

// Cmd32 是带显式流水号的头：帧体 [2B cmd][4B seq][proto]。
type Cmd32 struct{}

// Name 实现 Driver。
func (Cmd32) Name() string { return "cmd32" }

// Validate 实现 Driver。
func (Cmd32) Validate(opts map[string]any, desc *ProtoDesc, routes []ir.Route) error {
	if len(opts) > 0 {
		return fmt.Errorf("[codec:cmd32] 该驱动不接受 [codec] 参数，收到 %v", opts)
	}
	for _, r := range routes {
		if r.HasCmd && r.Cmd > 0xFFFF {
			return fmt.Errorf("[codec:cmd32] 路由 %s 的 req_cmd 0x%X 超出 2 字节上限", r.Name, r.Cmd)
		}
		if r.HasResp && r.RespCmd > 0xFFFF {
			return fmt.Errorf("[codec:cmd32] 路由 %s 的 resp_cmd 0x%X 超出 2 字节上限", r.Name, r.RespCmd)
		}
	}
	return nil
}

// Emit 实现 Driver。
func (Cmd32) Emit(g *codegen.GoFile, s ir.Service) error {
	emitTables(g, s, "cmd32")
	return nil
}

// trimPkg 去掉类型名的包前缀。
func trimPkg(typeName, pkg string) string {
	if len(typeName) > 0 && typeName[0] == '.' {
		typeName = typeName[1:]
	}
	prefix := pkg + "."
	if len(typeName) > len(prefix) && typeName[:len(prefix)] == prefix {
		return typeName[len(prefix):]
	}
	return typeName
}

func init() {
	register(Cmd16{})
	register(Cmd32{})
}

// TrimPkg 去掉类型名的包前缀（供 emitter 复用）。
func TrimPkg(typeName, pkg string) string { return trimPkg(typeName, pkg) }
