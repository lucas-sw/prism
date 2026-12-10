package main

import (
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/lucas-sw/prism/internal/gen/ir"
)

// 本文件实现 V1 的领域隔离红线检查（prism check 与 prism gen 共用）。
//
// 规则（单向 DAG）：
//  1. services/A 不得直接 import services/B —— 跨服务一律经 app/service（service.<Service>）。
//  2. app/service 不得 import services/* 或 internal/boot —— 这条是「零循环依赖」的根。
//  3. services/* 不得 import internal/boot（装配只能由 main.go 发起）。
//  4. 其余目录（internal/pb、internal/boot）不受限。

// cmdCheckV1 实现 prism check：契约校验 + 领域隔离红线。
func cmdCheckV1(args []string) int {
	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "✗", err)
		return 1
	}

	// 归一化即校验：ir.Build 内部完成关键字、路由、端点冲突的全部检查。
	proj, err := ir.Build(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "✗ 契约校验失败:", err)
		return 1
	}
	fmt.Printf("✓ 契约校验通过：%d 个协议、%d 个服务\n", len(proj.Protos), len(proj.Services))

	violations, err := checkIsolationV1(root, proj.Module)
	if err != nil {
		fmt.Fprintln(os.Stderr, "✗", err)
		return 1
	}
	if len(violations) > 0 {
		for _, v := range violations {
			fmt.Fprintln(os.Stderr, "✗", v)
		}
		fmt.Fprintf(os.Stderr, "\n共 %d 处违反领域隔离红线\n", len(violations))
		return 1
	}
	fmt.Println("✓ 领域隔离检查通过：services/* 无越界 import")
	return 0
}

// checkIsolationV1 扫描全工程的 import，返回违规列表。
func checkIsolationV1(root, module string) ([]string, error) {
	imports, err := collectImportsV1(root, module)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, ref := range imports {
		if msg := isolationViolation(ref.owner, ref.target); msg != "" {
			out = append(out, fmt.Sprintf("%s: %s", ref.file, msg))
		}
	}
	sort.Strings(out)
	return out, nil
}

// importRefV1 是一条 import 记录。
type importRefV1 struct {
	file   string
	owner  string // 相对工程根的目录
	target string // 相对模块根的 import 路径
}

// collectImportsV1 收集 services/ 与 gen/ 下全部 Go 文件的模块内 import。
func collectImportsV1(root, module string) ([]importRefV1, error) {
	var refs []importRefV1
	fset := token.NewFileSet()
	prefix := module + "/"

	for _, base := range []string{"services", "app"} {
		dir := filepath.Join(root, base)
		err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() || !strings.HasSuffix(path, ".go") {
				return err
			}
			file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if err != nil {
				return fmt.Errorf("[check:parse] %s: %w", path, err)
			}
			rel, _ := filepath.Rel(root, filepath.Dir(path))
			owner := filepath.ToSlash(rel)
			for _, spec := range file.Imports {
				importPath, err := strconv.Unquote(spec.Path.Value)
				if err != nil || !strings.HasPrefix(importPath, prefix) {
					continue
				}
				refs = append(refs, importRefV1{
					file:   filepath.ToSlash(path),
					owner:  owner,
					target: strings.TrimPrefix(importPath, prefix),
				})
			}
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	return refs, nil
}

// isolationViolation 返回单条 import 的违规说明；合法返回空串。
func isolationViolation(owner, target string) string {
	// 规则 2：app/service 是叶子，不得反向依赖服务与装配。
	if strings.HasPrefix(owner, "app/service/") {
		if target == "services" || strings.HasPrefix(target, "services/") {
			return "app/service 不得 import services/*（否则 services → app/service → services 形成循环依赖）"
		}
		if target == "internal/boot" || strings.HasPrefix(target, "internal/boot/") {
			return "app/service 不得 import internal/boot（装配只能由 main.go 发起）"
		}
		return ""
	}

	// 规则 3：服务层不得 import 装配层（internal/boot 自身互相引用是正常的）。
	if (target == "internal/boot" || strings.HasPrefix(target, "internal/boot/")) && strings.HasPrefix(owner, "services/") {
		return "services/* 不得 import internal/boot（服务只暴露 Handler/API，装配由 boot 完成）"
	}

	// 规则 1：服务之间一律经 app/service。
	if strings.HasPrefix(owner, "services/") {
		ownerSvc := serviceOf(owner)
		if svc, ok := serviceOfImport(target); ok && svc != ownerSvc {
			return fmt.Sprintf("服务 %s 不得直接 import 服务 %s（跨服务只能经 app/service 的 service.%s）",
				ownerSvc, svc, goIdentOf(svc))
		}
	}
	return ""
}

// serviceOf 从 "services/echo_server/..." 取出 echo_server。
func serviceOf(owner string) string {
	parts := strings.Split(strings.TrimPrefix(owner, "services/"), "/")
	if len(parts) == 0 {
		return ""
	}
	return parts[0]
}

// serviceOfImport 从 "services/echo_server" 取出服务名。
func serviceOfImport(target string) (string, bool) {
	if !strings.HasPrefix(target, "services/") {
		return "", false
	}
	rest := strings.TrimPrefix(target, "services/")
	if i := strings.Index(rest, "/"); i >= 0 {
		rest = rest[:i]
	}
	return rest, rest != ""
}

// goIdentOf 把服务名转 PascalCase（与 app/service 的门面变量名一致）。
func goIdentOf(s string) string {
	parts := strings.Split(s, "_")
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		b.WriteString(strings.ToUpper(p[:1]))
		b.WriteString(p[1:])
	}
	return b.String()
}
