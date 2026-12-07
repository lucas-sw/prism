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
	Owner string // 导入方相对工程根的目录，如 apps/ceis/controller
	Pkg   string // 被 import 的完整包路径
}

// checkIsolation 静态扫描 apps/ 与 internal/ 的 import，校验单向 DAG：
//
//	main.go → internal/gen/app → apps/<svc>/** → internal/gen/p → apps/<svc>/{proto,api}
//	                        └──→ internal/common ←──┘
//
// 五条规则：
//  1. internal/common 不得 import apps/* 或 internal/gen/*；
//  2. apps/<svc>/proto 只允许标准库、protobuf、prism pkg/* 与其他 apps/*/proto；
//  3. apps/<svc>/api 不得 import internal/gen/* 或 apps/* 业务包（允许 proto/common）；
//  4. apps/<svc> 业务层不得 import internal/gen/app 或其他服务业务包
//     （跨服白名单：apps/<other>/{proto,api}；同服务子包互引放行）；
//  5. internal/gen/p 不得 import internal/gen/app 或 apps/* 业务包
//     （放行 apps/<svc>/{proto,api}）。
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
		if msg := ruleViolation(ref.Owner, imp); msg != "" {
			violations = append(violations, fmt.Sprintf("%s: %s", ref.File, msg))
		}
	}
	sort.Strings(violations)
	return violations, nil
}

// ruleViolation 返回单条 import 的违规描述；合法返回空串。
func ruleViolation(owner, imp string) string {
	switch {
	case owner == "internal/common" || strings.HasPrefix(owner, "internal/common/"):
		if strings.HasPrefix(imp, "apps/") || strings.HasPrefix(imp, "internal/gen/") {
			return "internal/common 不得 import apps/* 或 internal/gen/*"
		}

	case isProtoLayer(owner):
		// 消息包 internal/pb/<group> 是共享层，协议契约层亦可引用。
		if strings.HasPrefix(imp, "internal/") && !isSharedProtocol(imp) {
			return fmt.Sprintf("协议契约层 %s 不得 import internal/*", owner)
		}
		// 允许引用其他消息包（同 proto 派生角色胶水需要引用基础协议消息）
		if svc, _, ok := splitAppPath(imp); ok {
			return fmt.Sprintf("协议契约层 %s 不得 import 服务 %s 的实现", owner, svc)
		}

	case isAPILayer(owner):
		if strings.HasPrefix(imp, "internal/gen/") {
			return "apps/<svc>/api 不得 import internal/gen/*"
		}
		if svc, _, ok := splitAppPath(imp); ok {
			return fmt.Sprintf("apps/<app>/api 不得 import 服务 %s 的实现（跨服只经 internal/pb）", svc)
		}

	case isGenPLayer(owner):
		if strings.HasPrefix(imp, "internal/gen/app") {
			return "internal/gen/p 不得 import internal/gen/app"
		}
		if svc, rest, ok := splitAppPath(imp); ok && !strings.HasPrefix(rest, "api") && rest != "" {
			return fmt.Sprintf("internal/gen/p 不得 import 服务 %s 的实现（跨服只经 internal/pb）", svc)
		}

	case strings.HasPrefix(owner, "apps/"):
		if imp == "internal/gen/app" || strings.HasPrefix(imp, "internal/gen/app/") {
			return "业务层不得反向 import internal/gen/app"
		}
		ownerSvc := secondSegment(owner)
		// internal/pb/<group> 是共享消息包，业务层可自由引用。
		if isSharedProtocol(imp) {
			return ""
		}
		impSvc, rest, ok := splitAppPath(imp)
		if !ok || impSvc == ownerSvc {
			return ""
		}
		// 跨 app 只允许引用对方的 api（强类型契约），实现细节一律禁止。
		if rest == "api" || strings.HasPrefix(rest, "api/") {
			return ""
		}
		return fmt.Sprintf("服务 %s 不得 import 服务 %s 的实现（跨服只允许 apps/%s/api）", ownerSvc, impSvc, impSvc)
	}
	return ""
}

// isSharedProtocol 判断 import 是否指向共享消息包 internal/pb/<group>。
//
// 消息代码统一落 internal/pb/<group>，任何层都可自由引用。
func isSharedProtocol(imp string) bool {
	return strings.HasPrefix(imp, "internal/pb/") || imp == "internal/pb"
}

// isGenPLayer 判断目录是否属于 <app>/internal/gen/p（全局门面）。
func isGenPLayer(owner string) bool {
	return owner == "internal/gen/p" || strings.Contains(owner, "/internal/gen/p")
}

// isProtoLayer 判断目录是否属于 apps/<svc>/proto。
func isProtoLayer(owner string) bool {
	parts := strings.Split(owner, "/")
	return len(parts) >= 3 && parts[0] == "apps" && parts[2] == "proto"
}

// isAPILayer 判断目录是否属于 apps/<svc>/api。
func isAPILayer(owner string) bool {
	parts := strings.Split(owner, "/")
	return len(parts) >= 3 && parts[0] == "apps" && parts[2] == "api"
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

// collectImports 解析工程内 apps/ 与 internal/ 下所有 .go 文件的 import。
func collectImports(root string) ([]importRef, error) {
	var out []importRef
	for _, dir := range []string{"apps", "internal"} {
		base := filepath.Join(root, dir)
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
