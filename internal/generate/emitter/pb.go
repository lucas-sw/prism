package emitter

import (
	"github.com/lucas-sw/prism/internal/generate/codegen"
	"github.com/lucas-sw/prism/internal/generate/ir"
)

// PbEmitter 产出发射命令号常量；.pb.go 由 pipeline 的 protoc 步骤生成。
type PbEmitter struct{}

// Name 实现 Emitter。
func (PbEmitter) Name() string { return "pb" }

// Emit 实现 Emitter。
//
// .pb.go 由 protoc 直接写盘（Pipeline 的 Compile 步骤），
// 这里只产出内存部分的 prism_pb.go：命令号常量与消息工厂。
func (e PbEmitter) Emit(p *ir.Project) ([]Artifact, error) {
	return e.emitPBCommands(p)
}

// emitPBCommands 按协议分组产出命令号常量（每组一个文件、一个包）。
//
// 报文按分组装配：internal/pb/<stem>/z_prism.go，package <stem>。
// 分组之间互不干扰，同名消息/命令不会冲突。
func (PbEmitter) emitPBCommands(p *ir.Project) ([]Artifact, error) {
	byProto := map[string][]ir.Service{}
	var order []string
	for _, svc := range sortedService(p) {
		stem := protoStem(svc.Proto)
		if _, ok := byProto[stem]; !ok {
			order = append(order, stem)
		}
		byProto[stem] = append(byProto[stem], svc)
	}

	var out []Artifact
	for _, stem := range order {
		g := codegen.NewGoFile(stem, Header)
		g.L("// 命令号常量：由 proto/%s 下全部 [[route]] 汇总生成。", stem)
		g.L("const (")
		seen := map[string]bool{}
		for _, svc := range byProto[stem] {
			for _, r := range svc.Routes {
				id := ir.GoIdent(r.Name)
				if r.HasCmd && !seen["Cmd"+id] {
					seen["Cmd"+id] = true
					g.L("\tCmd%s uint32 = 0x%02X", id, r.Cmd)
				}
				if r.HasResp && !seen["Cmd"+id+"Ans"] {
					seen["Cmd"+id+"Ans"] = true
					g.L("\tCmd%sAns uint32 = 0x%02X", id, r.RespCmd)
				}
			}
		}
		g.L(")")
		src, err := g.Bytes()
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{
			Path:    "internal/pb/" + stem + "/z_prism.go",
			Content: src,
			Policy:  Overwrite,
		})
	}
	return out, nil
}

// ProtoModule 返回消息包的 import 路径。
func ProtoModule(p *ir.Project) string { return p.Module + "/internal/pb" }

// ProtoPkgModule 返回某个协议分组的 pb 包导入路径。
//
// 报文按分组装配：一个 .proto 一个包（internal/pb/<stem>），
// 否则多组同名消息会在同一个包里 redeclare。
func ProtoPkgModule(p *ir.Project, protoPath string) string {
	return ProtoModule(p) + "/" + protoStem(protoPath)
}
