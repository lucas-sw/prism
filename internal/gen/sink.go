package gen

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/lucas-sw/prism/internal/gen/emitter"
	"github.com/lucas-sw/prism/internal/gen/ir"
)

// 本文件实现 Sink（唯一落盘点）与辅助步骤：protoc、api.go 扫描、命令号汇总、残留清理。

// sink 按策略写盘。
//
// Overwrite：每次重写（生成器所有）；
// CreateIfMissing：已存在则跳过（用户所有），从机制上保证手写代码不被覆盖。
func sink(root string, files []emitter.Artifact) error {
	for _, f := range sortedArtifacts(files) {
		path := filepath.Join(root, f.Path)
		if f.Policy == emitter.CreateIfMissing {
			if _, err := os.Stat(path); err == nil {
				continue
			}
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if f.Policy == emitter.Overwrite {
			// 生成物只读：重写前先解除只读。
			_ = os.Chmod(path, 0o644)
		}
		if err := os.WriteFile(path, f.Content, 0o644); err != nil {
			return err
		}
		if f.Policy == emitter.Overwrite {
			_ = os.Chmod(path, 0o444)
		}
	}
	return nil
}

// runProtoc 调用 protoc 输出 descriptor set。
func runProtoc(protoPath, descPath string) error {
	args := []string{
		"-I", filepath.Dir(protoPath),
		"--descriptor_set_out=" + descPath,
		"--include_imports",
		protoPath,
	}
	if out, err := exec.Command("protoc", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("[pipeline:protoc] %s: %w\n%s", filepath.Base(protoPath), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// scanFacades 用 AST 扫描 services/<name>/api.go 的对外方法。
func scanFacades(root string, services []ir.Service) ([]ir.Facade, error) {
	var out []ir.Facade
	fset := token.NewFileSet()
	for _, svc := range services {
		path := filepath.Join(root, "services", svc.Name, "api.go")
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("[pipeline:api] 解析 %s 失败: %w", path, err)
		}
		facade := ir.Facade{Service: svc.Name, Type: "API"}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || !fn.Name.IsExported() || fn.Type.Results == nil {
				continue
			}
			if recvName(fn.Recv) != "API" {
				continue
			}
			facade.Methods = append(facade.Methods, ir.Method{
				Name:    fn.Name.Name,
				Params:  renderFields(fset, fn.Type.Params),
				Results: renderFields(fset, fn.Type.Results),
			})
		}
		sort.Slice(facade.Methods, func(i, j int) bool { return facade.Methods[i].Name < facade.Methods[j].Name })
		out = append(out, facade)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Service < out[j].Service })
	return out, nil
}

// recvName 取接收者类型名（去掉 *）。
func recvName(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) == 0 {
		return ""
	}
	t := recv.List[0].Type
	if star, ok := t.(*ast.StarExpr); ok {
		t = star.X
	}
	if id, ok := t.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

// renderFields 把参数/返回值列表渲染成 Go 源码片段。
func renderFields(fset *token.FileSet, fl *ast.FieldList) string {
	if fl == nil || len(fl.List) == 0 {
		return ""
	}
	var parts []string
	for _, f := range fl.List {
		var typ bytes.Buffer
		if err := formatNode(&typ, fset, f.Type); err != nil {
			return ""
		}
		if len(f.Names) == 0 {
			parts = append(parts, typ.String())
			continue
		}
		for _, n := range f.Names {
			parts = append(parts, n.Name+" "+typ.String())
		}
	}
	return strings.Join(parts, ", ")
}

// formatNode 是 go/format.Node 的薄封装。
func formatNode(buf *bytes.Buffer, fset *token.FileSet, node ast.Node) error {
	return format.Node(buf, fset, node)
}

// emitPBCommands 把全部路由的命令号汇总成 gen/pb 下的常量与消息工厂。
func emitPBCommands(root string, proj *ir.Project) error {
	var b strings.Builder
	b.WriteString(emitter.Header)
	b.WriteString("\n\n// 命令号常量与消息工厂：由 proto/ 下的全部 [[route]] 汇总生成。\npackage pb\n\n")
	b.WriteString("import \"google.golang.org/protobuf/proto\"\n\n")

	b.WriteString("// 命令号常量。\nconst (\n")
	seen := map[string]bool{}
	for _, svc := range proj.Services {
		for _, r := range svc.Routes {
			id := ir.GoIdent(r.Name)
			if r.HasCmd && !seen["Cmd"+id] {
				seen["Cmd"+id] = true
				fmt.Fprintf(&b, "\tCmd%s uint32 = 0x%02X\n", id, r.Cmd)
			}
			if r.HasResp && !seen["Cmd"+id+"Ans"] {
				seen["Cmd"+id+"Ans"] = true
				fmt.Fprintf(&b, "\tCmd%sAns uint32 = 0x%02X\n", id, r.RespCmd)
			}
		}
	}
	b.WriteString(")\n\n")

	b.WriteString("// NewMessage 按命令号构造空消息。\nfunc NewMessage(cmd uint32) proto.Message {\n\tswitch cmd {\n")
	cases := map[string]bool{}
	for _, svc := range proj.Services {
		for _, r := range svc.Routes {
			if r.HasCmd && !cases[fmt.Sprintf("0x%02X", r.Cmd)] {
				cases[fmt.Sprintf("0x%02X", r.Cmd)] = true
				fmt.Fprintf(&b, "\tcase 0x%02X:\n\t\treturn &%s{}\n", r.Cmd, r.Req)
			}
			if r.HasResp && !cases[fmt.Sprintf("0x%02X", r.RespCmd)] {
				cases[fmt.Sprintf("0x%02X", r.RespCmd)] = true
				fmt.Fprintf(&b, "\tcase 0x%02X:\n\t\treturn &%s{}\n", r.RespCmd, r.Resp)
			}
		}
	}
	b.WriteString("\t}\n\treturn nil\n}\n")

	path := filepath.Join(root, "gen", "pb", "prism_pb.go")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	_ = os.Chmod(path, 0o644)
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return err
	}
	return os.Chmod(path, 0o444)
}

// pruneStale 删除不再产出的 prism 生成物（保留手写文件）。
func pruneStale(root string, proj *ir.Project, files []emitter.Artifact) error {
	produced := map[string]bool{"gen/pb/prism_pb.go": true}
	for _, f := range files {
		produced[filepath.ToSlash(f.Path)] = true
	}
	// .pb.go 由 protoc 产出，也要保留。
	for _, protoPath := range proj.Protos {
		produced["gen/pb/"+stem(protoPath)+".pb.go"] = true
	}

	for _, dir := range []string{filepath.Join(root, "gen", "boot"), filepath.Join(root, "gen", "p")} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				if err := pruneDetector(dir, e.Name(), filepath.Join(dir, e.Name()), produced, root); err != nil {
					return err
				}
				continue
			}
			if !strings.HasSuffix(e.Name(), ".go") || produced[filepath.ToSlash(rel(root, filepath.Join(dir, e.Name())))] {
				continue
			}
			path := filepath.Join(dir, e.Name())
			if isGenerated(path) {
				if err := os.Remove(path); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// pruneDetector 递归清理子目录里的残留生成物。
func pruneDetector(root, _, dir string, produced map[string]bool, baseRoot string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if e.IsDir() {
			if err := pruneDetector(root, e.Name(), path, produced, baseRoot); err != nil {
				return err
			}
			continue
		}
		if !strings.HasSuffix(e.Name(), ".go") || produced[filepath.ToSlash(rel(baseRoot, path))] {
			continue
		}
		if isGenerated(path) {
			if err := os.Remove(path); err != nil {
				return err
			}
		}
	}
	return nil
}

// isGenerated 判断文件是否是 prism 生成物（按文件头标记）。
func isGenerated(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return strings.HasPrefix(string(data), emitter.Header) || strings.Contains(string(data[:min(len(data), 120)]), emitter.Header)
}

// rel 返回相对路径。
func rel(root, path string) string {
	r, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(r)
}

// min 返回较小值。
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
