package codec

import (
	"fmt"

	"github.com/lucas-sw/prism/internal/gen/codegen"
	"github.com/lucas-sw/prism/internal/gen/ir"
)

// 本文件实现三个内置驱动：cmd16 / cmd32 / envelope。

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

// Envelope 是整帧即一个 protobuf 信封：命令号由 oneof 分支字段号承载。
type Envelope struct{}

// Name 实现 Driver。
func (Envelope) Name() string { return "envelope" }

// Validate 实现 Driver。
func (Envelope) Validate(opts map[string]any, desc *ProtoDesc, routes []ir.Route) error {
	msg, _ := opts["msg"].(string)
	if msg == "" {
		return fmt.Errorf("[codec:envelope] 缺少 msg -> Hint: [codec] msg = \"Packet\"")
	}
	m, ok := desc.Messages[msg]
	if !ok {
		return fmt.Errorf("[codec:envelope] 协议中找不到信封消息 %q", msg)
	}
	if _, err := branchOf(m, desc.Package); err != nil {
		return err
	}
	return nil
}

// ResolveCmds 实现 Resolver：把 oneof 分支字段号回填为命令号。
func (Envelope) ResolveCmds(opts map[string]any, desc *ProtoDesc, routes []ir.Route) ([]ir.Route, error) {
	msg, _ := opts["msg"].(string)
	m, ok := desc.Messages[msg]
	if !ok {
		return routes, fmt.Errorf("[codec:envelope] 协议中找不到信封消息 %q", msg)
	}
	branch, err := branchOf(m, desc.Package)
	if err != nil {
		return routes, err
	}
	out := make([]ir.Route, len(routes))
	copy(out, routes)
	for i := range out {
		if n, ok := branch[out[i].Req]; ok {
			out[i].Cmd, out[i].HasCmd = uint32(n), true
		}
		if out[i].Resp != "" {
			if n, ok := branch[out[i].Resp]; ok {
				out[i].RespCmd, out[i].HasResp = uint32(n), true
			}
		}
	}
	return out, nil
}

// Emit 实现 Driver。
func (Envelope) Emit(g *codegen.GoFile, s ir.Service) error {
	emitTables(g, s, "envelope")
	return nil
}

// branchOf 返回 消息名 → oneof 分支字段号。
func branchOf(m *Message, pkg string) (map[string]int32, error) {
	out := map[string]int32{}
	for _, fields := range m.Oneofs {
		for _, name := range fields {
			f, ok := m.Field(name)
			if !ok || f.TypeName == "" {
				continue
			}
			out[trimPkg(f.TypeName, pkg)] = f.Number
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("[codec:envelope] 信封消息 %q 的 oneof 没有消息分支 -> Hint: 用 oneof body { PingReq ping_req = 2; ... }", m.Name)
	}
	return out, nil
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
	register(Envelope{})
}

// TrimPkg 去掉类型名的包前缀（供 emitter 复用）。
func TrimPkg(typeName, pkg string) string { return trimPkg(typeName, pkg) }
