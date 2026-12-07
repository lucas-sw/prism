package emitter

import (
	"os"
	"os/exec"
	"path/filepath"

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
// 注意：这里只登记需要编译的协议；真正的 protoc 调用由 Pipeline 的
// PreStep 完成（因为它需要写盘才能拿到 .pb.go）。本方法返回空，
// 保证 Emitter 本身是纯内存的。
func (PbEmitter) Emit(p *ir.Project) ([]Artifact, error) {
	return nil, nil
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
