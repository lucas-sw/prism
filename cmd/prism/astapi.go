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

// pHooks 描述 internal/p 中用户可选钩子的形态。
type pHooks struct {
	Init  string // "" | "func" | "var"
	Close string // "" | "func" | "var"
}

// detectPHooks 用 go/ast 检查 internal/p 是否声明了可选生命周期钩子：
//
//	func initUser() error / var OnInit func() error
//	func closeUser() error / var OnClose func() error
//
// 只声明其中一种时按对应形态调用；都没有则不生成调用（p 层保持纯门面）。
func detectPHooks(proj *Project) (pHooks, error) {
	dir := filepath.Join(proj.Root, "internal", "p")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return pHooks{}, nil
		}
		return pHooks{}, err
	}

	var hooks pHooks
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, parser.SkipObjectResolution)
		if err != nil {
			return hooks, err
		}
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Recv != nil {
					continue
				}
				switch d.Name.Name {
				case "initUser":
					hooks.Init = "func"
				case "closeUser":
					hooks.Close = "func"
				}
			case *ast.GenDecl:
				if d.Tok != token.VAR {
					continue
				}
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for _, name := range vs.Names {
						switch name.Name {
						case "OnInit":
							hooks.Init = "var"
						case "OnClose":
							hooks.Close = "var"
						}
					}
				}
			}
		}
	}
	return hooks, nil
}
