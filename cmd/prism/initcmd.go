package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// 本文件实现 `prism init` 的新语义：
//
//	用户先在目标目录建 configs/，写好 proto 与 toml，
//	再由 init 校验它们并生成工程骨架（go.mod / main.go / internal/）。
//
// 与 scaffoldInit 的区别：scaffoldInit 建的是空骨架，
// 本文件负责「以已有契约为输入」生成骨架，并在写文件前完成全部校验。

// initOptions 是 prism init 的输入。
type initOptions struct {
	// Root 是目标工程目录。
	Root string
	// Module 是 Go 模块路径；为空时取目录名。
	Module string
	// Proto 与 TOML 是指定的契约文件（相对 configs/ 或绝对路径）；
	// 为空时自动扫描 configs/。
	Proto string
	TOML  string
}

// runInit 校验 configs 并生成工程骨架。
func runInit(opt initOptions) error {
	root, err := filepath.Abs(opt.Root)
	if err != nil {
		return fmt.Errorf("[init:path] 无法解析目标目录 %q: %w -> Hint: 检查路径是否存在", opt.Root, err)
	}

	cfgDir := filepath.Join(root, "configs")
	if _, err := os.Stat(cfgDir); err != nil {
		return fmt.Errorf(
			"[init:configs] 目录 %s 不存在 -> Hint: 先创建 configs/<group>/，放入 <group>.proto 与 <group>.server.toml", cfgDir)
	}

	// ① 选定契约
	specs, err := selectContracts(cfgDir, opt)
	if err != nil {
		return err
	}

	// ② 先校验，再写文件：任何失败都不留半成品
	if err := validateAppSpecs(specs); err != nil {
		return err
	}
	if err := checkProtosExist(specs); err != nil {
		return err
	}

	module := opt.Module
	if module == "" {
		module = filepath.Base(root)
		if module == "." || module == "/" {
			return fmt.Errorf(
				"[init:module] 无法从目录名推断模块路径 -> Hint: 用 -module example.com/yourproject 显式指定")
		}
	}

	// ③ 生成骨架
	if err := scaffoldInit(root, module, true); err != nil {
		return err
	}

	reportContracts(specs)
	return nil
}

// selectContracts 按 -proto/-toml 选定契约；未指定时扫描 configs。
func selectContracts(cfgDir string, opt initOptions) ([]appSpec, error) {
	// 显式指定 -toml 时只解析该文件：其他文件即使有语法错误也不应阻塞本次 init。
	if opt.TOML != "" && opt.Proto == "" {
		path := resolveUnder(cfgDir, opt.TOML)
		spec, err := loadAppSpec(path)
		if err != nil {
			return nil, err
		}
		return []appSpec{spec}, nil
	}

	all, err := loadAppSpecs(cfgDir)
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, fmt.Errorf(
			"[init:contracts] %s 下没有找到任何 .toml 契约 -> Hint: 放入 <group>.server.toml（至少一个）", cfgDir)
	}

	// 未指定任何参数：全部采用。
	if opt.Proto == "" && opt.TOML == "" {
		return all, nil
	}

	var picked []appSpec
	for _, s := range all {
		if opt.TOML != "" && !samePath(resolveUnder(cfgDir, opt.TOML), s.Source) {
			continue
		}
		if opt.Proto != "" && !samePath(resolveUnder(cfgDir, opt.Proto), s.Proto) {
			continue
		}
		picked = append(picked, s)
	}
	if len(picked) == 0 {
		return nil, fmt.Errorf(
			"[init:contracts] 指定的 -proto/-toml 没有匹配到任何契约 -> Hint: 检查路径是否在 %s 下，或去掉参数让 init 自动扫描", cfgDir)
	}
	return picked, nil
}

// checkProtosExist 确认每个契约指向的 proto 文件都真实存在。
func checkProtosExist(specs []appSpec) error {
	for _, s := range specs {
		if _, err := os.Stat(s.Proto); err != nil {
			return fmt.Errorf(
				"[init:proto] %s 指向的 proto 不存在: %s -> Hint: 确认 -proto 路径，或 toml 里的 proto 字段与本文件同目录",
				filepath.Base(s.Source), s.Proto)
		}
	}
	return nil
}

// reportContracts 在骨架生成后补充契约摘要。
func reportContracts(specs []appSpec) {
	fmt.Println()
	fmt.Printf("  契约 %d 份：\n", len(specs))
	for _, s := range specs {
		fmt.Printf("    %-24s %-6s proto=%s\n", filepath.Base(s.Source), s.Type, filepath.Base(s.Proto))
	}
}

// resolveUnder 把相对路径按 base 解析；绝对路径原样返回。
//
// 用户可能传入 "a.server.toml"（相对 configs/），也可能是
// "configs/a/a.server.toml"（相对工程根）。两种都支持：
// 若路径已经包含 base 或其父目录，则不再重复拼接。
func resolveUnder(base, p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	// 已含 configs/ 前缀（如 configs/a/a.server.toml）：按工程根解析。
	if strings.Contains(filepath.ToSlash(p), "/"+filepath.Base(base)+"/") ||
		strings.HasPrefix(filepath.ToSlash(p), filepath.Base(base)+"/") {
		if filepath.IsAbs(p) {
			return p
		}
		// 相对工程根：base 的父目录即为工程根。
		return filepath.Join(filepath.Dir(base), p)
	}
	return filepath.Join(base, p)
}

// samePath 比较两个路径是否指向同一文件（解析为绝对路径后比较）。
func samePath(a, b string) bool {
	aa, err1 := filepath.Abs(a)
	bb, err2 := filepath.Abs(b)
	if err1 != nil || err2 != nil {
		return a == b
	}
	return aa == bb
}
