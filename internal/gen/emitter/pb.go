package emitter

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/lucas-sw/prism/internal/gen/codegen"
	"github.com/lucas-sw/prism/internal/gen/ir"
)

// PbEmitter 调用 protoc 把 .proto 编译成 gen/pb 下的 .pb.go。
//
// 这是唯一会产生外部进程的发射器；.pb.go 由 protoc-gen-go 产出，
// 因此本发射器不手写 Go。多个服务共用同一份 .proto 时只编译一次。
type PbEmitter struct{}

// Name 实现 Emitter。
func (PbEmitter) Name() string { return "pb" }

// Emit 实现 Emitter。
//
// .pb.go 由 protoc 直接写盘（Pipeline 的 Compile 步骤），
// 这里只产出内存部分的 prism_pb.go：命令号常量与消息工厂。
func (PbEmitter) Emit(p *ir.Project) ([]Artifact, error) {
	src, err := emitPBCommands(p)
	if err != nil {
		return nil, err
	}
	return []Artifact{{Path: "gen/pb/prism_pb.go", Content: src, Policy: Overwrite}}, nil
}

// emitPBCommands 把全部路由的命令号汇总成常量与消息工厂（纯内存）。
func emitPBCommands(p *ir.Project) ([]byte, error) {
	g := codegen.NewGoFile("pb", Header)
	g.Use("google.golang.org/protobuf/proto")

	g.L("// 命令号常量与消息工厂：由 proto/ 下的全部 [[route]] 汇总生成。")
	g.L("const (")
	seen := map[string]bool{}
	for _, svc := range sortedService(p) {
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
	g.L("")

	g.L("// NewMessage 按命令号构造空消息。")
	g.L("func NewMessage(cmd uint32) proto.Message {")
	g.L("\tswitch cmd {")
	cases := map[string]bool{}
	for _, svc := range sortedService(p) {
		for _, r := range svc.Routes {
			if r.HasCmd && !cases[fmt.Sprintf("0x%02X", r.Cmd)] {
				cases[fmt.Sprintf("0x%02X", r.Cmd)] = true
				g.L("\tcase 0x%02X:", r.Cmd)
				g.L("\t\treturn &%s{}", r.Req)
			}
			if r.HasResp && !cases[fmt.Sprintf("0x%02X", r.RespCmd)] {
				cases[fmt.Sprintf("0x%02X", r.RespCmd)] = true
				g.L("\tcase 0x%02X:", r.RespCmd)
				g.L("\t\treturn &%s{}", r.Resp)
			}
		}
	}
	g.L("\t}")
	g.L("\treturn nil")
	g.L("}")

	return g.Bytes()
}

// ProtoModule 返回消息包的 import 路径。
func ProtoModule(p *ir.Project) string { return p.Module + "/gen/pb" }

// CompileProto 用 protoc 生成 .pb.go。
func CompileProto(root, module, protoPath string) error {
	out := filepath.Join(root, "gen", "pb")
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	args := []string{
		"-I", filepath.Dir(protoPath),
		"--go_out=" + out,
		"--go_opt=paths=source_relative",
		"--go_opt=M" + filepath.Base(protoPath) + "=" + module + "/gen/pb;pb",
		protoPath,
	}
	if o, err := exec.Command("protoc", args...).CombinedOutput(); err != nil {
		return &compileError{path: protoPath, out: string(o), err: err}
	}
	return nil
}

// compileError 是 protoc 失败的错误。
type compileError struct {
	path string
	out  string
	err  error
}

func (e *compileError) Error() string {
	return "protoc " + filepath.Base(e.path) + ": " + e.err.Error() + "\n" + e.out
}

func (e *compileError) Unwrap() error { return e.err }
