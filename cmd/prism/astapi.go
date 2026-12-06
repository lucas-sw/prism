package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
)

// detectCrossServiceAPIs 用 go/ast 扫描 internal/p 下的 Go 文件，
// 找出已声明的 <Title>API interface，返回「服务名 -> 是否声明」。
//
// 服务名为小写形式；例如 type CeisAPI interface{} → "ceis"。
func detectCrossServiceAPIs(proj *Project) (map[string]bool, error) {
	dir := filepath.Join(proj.Root, "internal", "p")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]bool{}, nil
		}
		return nil, err
	}

	// 先收集所有 interface 名
	declared := map[string]bool{}
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			ts, ok := n.(*ast.TypeSpec)
			if !ok {
				return true
			}
			if _, ok := ts.Type.(*ast.InterfaceType); ok {
				declared[ts.Name.Name] = true
			}
			return true
		})
	}

	out := map[string]bool{}
	for _, s := range proj.Services {
		if declared[s.APIType()] {
			out[s.Name] = true
		}
	}
	return out, nil
}
