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
	Owner string // 导入方相对工程根的目录，如 apps/ceis
	Pkg   string // 被 import 的完整包路径
}

// checkIsolation 静态扫描 import，校验单向 DAG：
//
//		main.go → internal/app → apps/<svc> → internal/p → apps/<svc>/proto
//
//	 1. apps/<A>（含子包）不得 import apps/<B> 业务包；唯一白名单是 apps/<B>/proto。
//	    同服务内部子包互引放行。
//	 2. apps/<svc>（含子包）不得反向 import internal/app。
//	 3. apps/<svc>/proto 是协议契约层，只允许标准库、protobuf 与 prism 运行时（pkg/*）；
//	    不得 import 任何 module 内 apps/* 或 internal/*。
//	 4. internal/p 不得 import apps/<svc> 业务包或 internal/app；
//	    允许 import apps/<svc>/proto。
func checkIsolation(root string) ([]string, error) {
	module, err := readModule(root)
	if err != nil {
		return nil, err
	}
	refs, err := collectImports(root)
	if err != nil {
		return nil, err
	}

	var violations []string
	for _, ref := range refs {
		if !strings.HasPrefix(ref.Pkg, module+"/") {
			continue
		}
		imp := strings.TrimPrefix(ref.Pkg, module+"/")

		switch {
		case isProtoOwner(ref.Owner):
			// 协议契约层：仅允许标准库、protobuf 与 pkg/* 运行时
			if strings.HasPrefix(imp, "apps/") || strings.HasPrefix(imp, "internal/") {
				violations = append(violations, fmt.Sprintf(
					"%s: 协议契约层 apps/%s/proto 不得 import 工程内部包 %s",
					ref.File, secondSegment(ref.Owner), ref.Pkg))
			}

		case strings.HasPrefix(ref.Owner, "apps/"):
			ownerSvc := secondSegment(ref.Owner)

			// 业务层不得反向依赖装配层
			if imp == "internal/app" || strings.HasPrefix(imp, "internal/app/") {
				violations = append(violations, fmt.Sprintf(
					"%s: 服务 %s 不得 import internal/app", ref.File, ownerSvc))
				continue
			}

			impSvc, impRest, isApp := splitAppPath(imp)
			if !isApp {
				continue
			}
			if impSvc == ownerSvc {
				continue // 同服务子包互引放行
			}
			if impRest == "proto" {
				continue // 跨服只允许引用协议包
			}
			violations = append(violations, fmt.Sprintf(
				"%s: 服务 %s 不得 import 服务 %s 的业务包（仅允许 %s/apps/%s/proto）",
				ref.File, ownerSvc, impSvc, module, impSvc))

		case ref.Owner == "internal/p" || strings.HasPrefix(ref.Owner, "internal/p/"):
			if imp == "internal/app" || strings.HasPrefix(imp, "internal/app/") {
				violations = append(violations, fmt.Sprintf(
					"%s: internal/p 不得 import internal/app", ref.File))
				continue
			}
			if impSvc, impRest, isApp := splitAppPath(imp); isApp {
				if impRest != "proto" {
					violations = append(violations, fmt.Sprintf(
						"%s: internal/p 不得 import 服务 %s 的业务包（仅允许 %s/apps/%s/proto）",
						ref.File, impSvc, module, impSvc))
				}
			}
		}
	}
	sort.Strings(violations)
	return violations, nil
}

// isProtoOwner 判断目录是否属于协议契约层 apps/<svc>/proto（含其子包）。
func isProtoOwner(owner string) bool {
	parts := strings.Split(owner, "/")
	return len(parts) >= 3 && parts[0] == "apps" && parts[2] == "proto"
}

// secondSegment 返回 "apps/ceis/state" -> "ceis"。
func secondSegment(path string) string {
	parts := strings.SplitN(path, "/", 3)
	if len(parts) < 2 {
		return ""
	}
	return parts[1]
}

// splitAppPath 判断内部路径是否指向 apps/<svc>[...]，返回服务名与剩余部分。
func splitAppPath(imp string) (svc, rest string, ok bool) {
	if !strings.HasPrefix(imp, "apps/") {
		return "", "", false
	}
	trimmed := strings.TrimPrefix(imp, "apps/")
	parts := strings.SplitN(trimmed, "/", 2)
	if len(parts) == 1 {
		return parts[0], "", true
	}
	return parts[0], parts[1], true
}

// collectImports 解析工程内所有 .go 文件的 import，并标注导入方目录。
func collectImports(root string) ([]importRef, error) {
	dirs := []string{"apps", "internal"}
	var out []importRef
	for _, d := range dirs {
		base := filepath.Join(root, d)
		err := filepath.WalkDir(base, func(path string, e os.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return nil
				}
				return err
			}
			if e.IsDir() || !strings.HasSuffix(path, ".go") {
				return nil
			}
			refs, err := parseImports(path)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, filepath.Dir(path))
			if err != nil {
				return err
			}
			owner := filepath.ToSlash(rel)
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
		out = append(out, importRef{Pkg: p})
	}
	return out, nil
}
