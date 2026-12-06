package main

import (
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// importRef 是一条 import 记录。
type importRef struct {
	File  string // 文件路径
	Owner string // 导入方在 internal 下的相对目录，如 service/ceis
	Pkg   string // 被 import 的包，如 internal/service/ceis
}

// checkIsolation 静态扫描 internal/ 下的 import，校验 3 条隔离红线。
//
//  1. internal/service/<A> 不得 import 任何 internal/service/<B>
//  2. internal/p 不得 import internal/service/* 与 internal/app
//  3. internal/infra/* 不得 import internal/p、internal/service/*、internal/app
func checkIsolation(root string) ([]string, error) {
	module, err := readModule(root)
	if err != nil {
		return nil, err
	}
	refs, err := collectImports(filepath.Join(root, "internal"))
	if err != nil {
		return nil, err
	}

	var violations []string
	for _, ref := range refs {
		owner := ref.Owner
		switch {
		case strings.HasPrefix(owner, "service/"):
			if other, ok := strings.CutPrefix(ref.Pkg, module+"/internal/service/"); ok {
				// 双方都只取第一段服务名：服务内子包之间的相互引用属于同一服务，不算跨服务。
				otherSvc := strings.SplitN(other, "/", 2)[0]
				own := strings.SplitN(strings.TrimPrefix(owner, "service/"), "/", 2)[0]
				if otherSvc != own {
					violations = append(violations, fmt.Sprintf(
						"%s: 服务 %s 不得 import 其他服务 %s", ref.File, own, otherSvc))
				}
			}
		case owner == "p":
			if strings.HasPrefix(ref.Pkg, module+"/internal/service/") {
				violations = append(violations, fmt.Sprintf(
					"%s: internal/p 不得 import internal/service/*", ref.File))
			}
			if ref.Pkg == module+"/internal/app" {
				violations = append(violations, fmt.Sprintf(
					"%s: internal/p 不得 import internal/app", ref.File))
			}
		case strings.HasPrefix(owner, "infra/"):
			for _, bad := range []string{module + "/internal/p", module + "/internal/app"} {
				if ref.Pkg == bad || strings.HasPrefix(ref.Pkg, bad+"/") {
					violations = append(violations, fmt.Sprintf(
						"%s: internal/infra 不得 import %s", ref.File, strings.TrimPrefix(bad, module+"/")))
				}
			}
			if strings.HasPrefix(ref.Pkg, module+"/internal/service/") {
				violations = append(violations, fmt.Sprintf(
					"%s: internal/infra 不得 import internal/service/*", ref.File))
			}
		}
	}
	sort.Strings(violations)
	return violations, nil
}

// collectImports 解析 dir 下所有 .go 文件的 import，并标注导入方所在目录。
func collectImports(dir string) ([]importRef, error) {
	var out []importRef
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		refs, err := parseImports(path)
		if err != nil {
			return err
		}
		owner, _ := filepath.Rel(dir, filepath.Dir(path))
		owner = filepath.ToSlash(owner)
		for i := range refs {
			refs[i].Owner = owner
			refs[i].File = path
		}
		out = append(out, refs...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// parseImports 用 go/parser 解析单文件的 import。
func parseImports(path string) ([]importRef, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var out []importRef
	for _, spec := range f.Imports {
		p, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		out = append(out, importRef{File: path, Pkg: p})
	}
	return out, nil
}
