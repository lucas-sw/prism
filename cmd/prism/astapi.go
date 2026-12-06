package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
)

// detectCrossServiceAPIs 用 go/ast 扫描 apps/<svc>/api/*.go，
// 找出已声明的 `type API interface` 跨服契约，返回「服务名 -> 是否声明」。
func detectCrossServiceAPIs(proj *Project) (map[string]bool, error) {
	out := map[string]bool{}
	fset := token.NewFileSet()
	for _, s := range proj.Services {
		dir := filepath.Join(proj.Root, "apps", s.Name, "api")
		entries, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
				continue
			}
			file, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, parser.SkipObjectResolution)
			if err != nil {
				return nil, err
			}
			if hasAPIInterface(file) {
				out[s.Name] = true
			}
		}
	}
	return out, nil
}

// hasAPIInterface 判断文件中是否声明了名为 API 的 interface。
func hasAPIInterface(file *ast.File) bool {
	found := false
	ast.Inspect(file, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if !ok || ts.Name.Name != "API" {
			return true
		}
		if _, ok := ts.Type.(*ast.InterfaceType); ok {
			found = true
		}
		return true
	})
	return found
}
