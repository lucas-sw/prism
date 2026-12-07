package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// 本文件实现 `prism init` 的语义与落盘流程。
//
// 用法（唯一形态，不猜）：
//
//	prism init [dir] [-m|--module <go-module>]
//
//	[dir]     工程落盘目录，默认 "."。不存在则逐级创建。
//	-m        写进 go.mod 的 module；省略时取目录基名，已有 go.mod 则沿用其 module。
//
// 目标目录的三种状态决定做什么：
//  1. 不存在 / 空目录     → 生成骨架（go.mod / main.go / internal/common）
//  2. 有 contracts/ 契约    → 先校验契约，再生成骨架（任何失败都不落盘）
//  3. 有内容但没有 contracts → 报错，不猜用户意图

// initOptions 是 prism init 的输入。
type initOptions struct {
	// Root 是工程落盘目录。
	Root string
	// Module 是 -m 的取值。
	Module string
	// ModuleSet 表示是否显式传了 -m（用于区分「省略」与「传空」）。
	ModuleSet bool
	// Proto 与 TOML 是指定的契约文件（相对 contracts/ 或绝对路径）；
	// 为空时自动扫描 contracts/。
	Proto string
	TOML  string
	// Out 是报告输出目标；nil 表示 os.Stdout。测试用它捕获终端文案。
	Out io.Writer
	// Silent 为 true 时不打印（供内部调用）。
	Silent bool
}

// runInit 执行 init 并打印报告（CLI 入口）。
func runInit(opt initOptions) error {
	rep, err := initProject(opt)
	if err != nil {
		return err
	}
	if opt.Silent {
		return nil
	}
	out := opt.Out
	if out == nil {
		out = os.Stdout
	}
	rep.render(out, nil)
	return nil
}

// scaffoldInit 生成最小工程骨架（无契约模式）。
//
// 保留该函数供既有测试与内部调用：它是 initProject 的静默薄封装。
func scaffoldInit(root, module string, hasContracts bool) error {
	return runInit(initOptions{
		Root:      root,
		Module:    module,
		ModuleSet: module != "",
		Silent:    true,
	})
}

// initProject 完成全部校验与落盘，返回可渲染的报告。
func initProject(opt initOptions) (*initReport, error) {
	// ① 参数语义守卫：位置参数是目录，不是模块路径。
	if modulePathLike(opt.Root) {
		return nil, fmt.Errorf(
			"[init:arg] %q 看起来像 Go module 路径 -> Hint: 请使用：prism init <目录名> -m <module>", opt.Root)
	}

	abs, err := filepath.Abs(opt.Root)
	if err != nil {
		return nil, fmt.Errorf("[init:path] 无法解析目标目录 %q: %w -> Hint: 检查路径拼写", opt.Root, err)
	}
	state, err := inspectDir(abs)
	if err != nil {
		return nil, err
	}

	// ② 选定并校验契约（必须在写任何文件之前完成）。
	specs, contractsMode, err := collectContracts(abs, state, opt)
	if err != nil {
		return nil, err
	}

	// ③ 解析 module（此时目录可能还不存在，只读探测 go.mod）。
	module, moduleNote, err := resolveModule(abs, opt)
	if err != nil {
		return nil, err
	}

	// ④ 目标目录就位：不存在时整棵创建，随后写入骨架。
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, fmt.Errorf("[init:dir] 无法创建目录 %s: %w -> Hint: 检查父目录权限", abs, err)
	}

	proxy := resolveModuleSource()
	rep := newInitReport(abs, module, moduleNote, state != dirHasFiles, proxy)
	if contractsMode {
		rep.addContracts(specs)
	}

	proj := &Project{Root: abs, Module: module}
	if err := writeGoMod(proj, &rep.Proxy, rep); err != nil {
		return nil, err
	}
	if err := applyScaffold(proj, rep); err != nil {
		return nil, err
	}
	// apps/ 与 contracts/ 是约定目录：创建但不覆盖，也不当成「文件」报告。
	for _, dir := range []string{"apps", "contracts"} {
		if err := os.MkdirAll(filepath.Join(abs, dir), 0o755); err != nil {
			return nil, fmt.Errorf("[init:dir] 无法创建 %s/: %w -> Hint: 检查目录权限", dir, err)
		}
	}
	return rep, nil
}

// collectContracts 判断本次是否为契约模式，并完成契约校验。
//
// 契约是「有就校验、没有就只生成骨架」，而不是 init 的硬前置条件：
// init 之后用户才去写 contracts/，重复执行 init 不能因此报错。
func collectContracts(abs string, state dirState, opt initOptions) ([]appSpec, bool, error) {
	cfgDir := filepath.Join(abs, "contracts")

	switch {
	case state != dirHasFiles:
		// 空目录 / 新目录：没有契约是正常的，生成纯骨架。
		return nil, false, nil
	case !dirExists(cfgDir):
		return nil, false, fmt.Errorf(
			"[init:contracts] 目录 %s 已有内容但没有 contracts/ -> Hint: 先把契约放进 contracts/<group>/，或在空目录执行 prism init", abs)
	case !hasContractFiles(cfgDir) && opt.Proto == "" && opt.TOML == "":
		// contracts/ 存在但还没写契约（首次 init 之后的常态）：同样只补骨架。
		return nil, false, nil
	}

	specs, err := selectContracts(cfgDir, opt)
	if err != nil {
		return nil, false, err
	}
	if err := validateAppSpecs(specs); err != nil {
		return nil, false, err
	}
	if err := checkProtosExist(specs); err != nil {
		return nil, false, err
	}
	return specs, true, nil
}

// hasContractFiles 判断 contracts/ 下是否存在任何 .toml 文件。
//
// 只看存在性、不做解析：解析失败时仍应交给 selectContracts 报出带路径的真实错误，
// 而不是被误判成「还没有契约」。
func hasContractFiles(cfgDir string) bool {
	found := false
	_ = filepath.WalkDir(cfgDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".toml") {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// resolveModule 决定 go.mod 的 module，并给出可读来源说明。
func resolveModule(abs string, opt initOptions) (string, string, error) {
	// 已有 go.mod：始终以它为准，绝不悄悄改写别人的模块名。
	if cur, err := readModule(abs); err == nil && cur != "" {
		if opt.ModuleSet && opt.Module != "" && opt.Module != cur {
			return cur, fmt.Sprintf("沿用已有 go.mod 的 module；-m %s 未生效（要改请直接改 go.mod）", opt.Module), nil
		}
		return cur, "沿用已有 go.mod 的 module", nil
	}

	// 显式传了 -m（或程序内直接给了 Module）就采纳，不再按目录名猜。
	if opt.ModuleSet || opt.Module != "" {
		if err := validModulePath(opt.Module); err != nil {
			return "", "", err
		}
		return opt.Module, "由 -m 指定", nil
	}

	base := filepath.Base(abs)
	if base == "." || base == string(filepath.Separator) || base == "" {
		return "", "", fmt.Errorf(
			"[init:module] 无法从目录 %s 推断模块路径 -> Hint: 用 -m 显式指定，如 prism init <目录名> -m example.com/yourproject", abs)
	}
	if err := validModulePath(base); err != nil {
		return "", "", fmt.Errorf(
			"[init:module] 目录基名 %q 不是合法的模块路径 -> Hint: 用 -m 显式指定，如 prism init %s -m example.com/%s",
			base, base, strings.ToLower(strings.NewReplacer(".", "-", " ", "-", "_", "-").Replace(base)))
	}

	note := "未指定 -m，默认取目录名"
	if parent := findProjectRoot(filepath.Dir(abs)); parent != "" {
		if parentModule, err := readModule(parent); err == nil && parentModule != "" {
			note += fmt.Sprintf("；目标位于模块 %s 内，将创建独立模块", parentModule)
		}
	}
	return base, note, nil
}

// resolveModuleSource 把 `prism proxy` 的配置解析成输出用的来源说明。
func resolveModuleSource() moduleSource {
	src, err := loadProxy()
	if err != nil {
		fmt.Fprintf(os.Stderr, "! 读取 proxy 配置失败（按默认 GitHub 处理）：%v\n", err)
		return moduleSource{Kind: "github"}
	}
	switch {
	case src == "":
		return moduleSource{Kind: "github"}
	case isLocalDir(src):
		return moduleSource{Kind: "local", Value: src}
	default:
		return moduleSource{Kind: "proxy", Value: src}
	}
}

// writeGoMod 写入 go.mod（仅首次），并按 proxy 配置补 replace，最后回填真实状态。
func writeGoMod(proj *Project, src *moduleSource, rep *initReport) error {
	path := filepath.Join(proj.Root, "go.mod")
	if fileExists(path) {
		rep.record(path, actionSkipped)
		if v, ok := hasReplace(path, prismImportPath); ok {
			src.Replaced = true
			if src.Kind == "local" && v != "" {
				src.Value = v
			}
		}
		return nil
	}

	content := goModTemplate(proj.Module)
	if src.Kind == "local" {
		content += "\n// 由 `prism proxy` 指定：使用本地 prism 源码\nreplace " + prismImportPath + " => " + src.Value + "\n"
	}
	if err := writeFile(path, []byte(content)); err != nil {
		return err
	}
	rep.record(path, actionCreated)
	src.WroteReplace = src.Kind == "local"
	src.Replaced = src.WroteReplace
	return nil
}

// selectContracts 按 -proto/-toml 选定契约；未指定时扫描 contracts。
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

// dirExists 判断路径是否是指向目录且存在。
func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// resolveUnder 把相对路径按 base 解析；绝对路径原样返回。
//
// 用户可能传入 "a.server.toml"（相对 contracts/），也可能是
// "contracts/a/a.server.toml"（相对工程根）。两种都支持：
// 若路径已经包含 base 或其父目录，则不再重复拼接。
func resolveUnder(base, p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	// 已含 contracts/ 前缀（如 contracts/a/a.server.toml）：按工程根解析。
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
