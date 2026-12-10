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
			// 历史版本把生成物设成 0444，这里兼容：重写前先解除只读。
			_ = os.Chmod(path, 0o644)
		}
		// 生成物保持可写：Go 工具链、IDE 与「手工改一版再改回来」都需要写权限；
		// 只读会让人误以为文件坏了，也会挡住 gofmt/goimports。
		if err := os.WriteFile(path, f.Content, 0o644); err != nil {
			return err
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
//
// overlay 是「本次生成即将写入」的文件内容（相对路径 → 源码）。
// 首次生成时 api.go 还没落盘，必须从内存里读，否则门面永远为空，
// 只有第二次 gen 才能看到 app.<Service>。
func scanFacades(root string, services []ir.Service, overlay map[string][]byte) ([]ir.Facade, error) {
	var out []ir.Facade
	fset := token.NewFileSet()
	for _, svc := range services {
		rel := filepath.Join("services", svc.Name, "api.go")
		path := filepath.Join(root, rel)
		// overlay 里是「本次生成即将覆盖」的内容（public 路由生成的 api.go），
		// 优先级高于磁盘；手写 api.go 不在 overlay 里，仍以磁盘为准。
		//
		// src 必须是 any 而不是 []byte：typed nil 装进接口后不等于 nil，
		// parser 会把它当成 0 字节源码并报 EOF。
		var src any
		if b, ok := overlay[filepath.ToSlash(rel)]; ok {
			src = b
		} else if _, statErr := os.Stat(path); statErr != nil {
			continue
		}
		file, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("[pipeline:api] 解析 %s 失败: %w", path, err)
		}
		facade := ir.Facade{Service: svc.Name, Type: "API", NewAPIArgs: -1}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			// 不再过滤无返回值的方法：api.go 里 func (a *API) Notify(id string)
			// 这类方法同样要进入 app/service 的接口定义。
			if !ok || !fn.Name.IsExported() {
				continue
			}
			// NewAPI 决定装配层怎么注入：参数个数未知时盲注 nil 会编译失败。
			if fn.Recv == nil && fn.Name.Name == "NewAPI" {
				n := len(fn.Type.Params.List)
				facade.NewAPIArgs = n
				continue
			}
			if fn.Recv == nil || recvName(fn.Recv) != "API" {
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

// pruneStale 删除不再产出的 prism 生成物（保留手写文件）。
// legacyGenerated 是「旧文件名 → 新文件名」，用于升级时清理历史产物。
var legacyGenerated = map[string]string{
	"session.go": "z_session.go",
	"timer.go":   "z_timer.go",
}

func pruneStale(root string, proj *ir.Project, files []emitter.Artifact) error {
	produced := map[string]bool{}
	for _, f := range files {
		produced[filepath.ToSlash(f.Path)] = true
	}
	// .pb.go 由 protoc 产出，也要保留。
	for _, protoPath := range proj.Protos {
		produced["internal/pb/"+stem(protoPath)+"/"+stem(protoPath)+".pb.go"] = true
	}

	// services/<svc>/handler 下的历史生成物重命名（session.go → z_session.go 等）。
	// 旧文件带着 DO NOT EDIT 头，删掉不会误伤手写代码。
	for _, svc := range proj.Services {
		dir := filepath.Join(root, "services", svc.Name, "handler")
		for old, renamed := range legacyGenerated {
			oldPath := filepath.Join(dir, old)
			newPath := filepath.Join(dir, renamed)
			// 新文件已落盘（CreateIfMissing 的在，覆盖式的也在）才删旧文件。
			if _, err := os.Stat(newPath); err != nil {
				continue
			}
			if !isGenerated(oldPath) {
				continue // 用户改过的旧文件，保留
			}
			if err := os.Remove(oldPath); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}

	// 旧布局 gen/ 已改名为 app/：整目录清理（全是生成物）。
	if legacy := filepath.Join(root, "gen"); legacyExists(legacy) {
		if err := os.RemoveAll(legacy); err != nil {
			return err
		}
	}

	for _, dir := range []string{filepath.Join(root, "internal", "boot"), filepath.Join(root, "app", "service")} {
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

// legacyExists 判断旧布局目录是否存在。
func legacyExists(dir string) bool {
	_, err := os.Stat(dir)
	return err == nil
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
