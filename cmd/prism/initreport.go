package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// 本文件是 `prism init` 的「输出层」：记录每个骨架文件的实际动作，
// 再按固定顺序渲染成终端文案。
//
// 设计要点：
//   - 落盘与打印解耦：落盘函数只记录动作，渲染函数只读动作，
//     「说创建了就一定创建了」由数据结构保证，而不是靠两处代码保持一致；
//   - 所有文件路径都渲染成相对工程根目录的形式，终端里看到的就是工程内的路径。

// fileAction 是一个骨架文件在本次执行中的实际结果。
type fileAction int

const (
	actionCreated fileAction = iota // 本次新写入
	actionSkipped                   // 已存在，按约定保留未覆盖
)

// String 返回中文动作名。
func (a fileAction) String() string {
	switch a {
	case actionCreated:
		return "新创建"
	default:
		return "已存在（跳过）"
	}
}

// initReport 记录一次 `prism init` 的全部事实，用于渲染终端输出。
type initReport struct {
	// Dir 是工程根的绝对路径（渲染时原样打印）。
	Dir string
	// Module 是最终写入 / 沿用的 go.mod module。
	Module string
	// ModuleNote 说明 module 的来源（默认推导、显式指定、沿用现有、冲突保留）。
	ModuleNote string
	// Fresh 表示目标目录在本次执行前不存在（整体新建）。
	Fresh bool

	// Created / Skipped 是骨架文件，按相对工程根目录的路径升序排列。
	Created []string
	Skipped []string

	// Contracts 是从 configs/ 选中的契约。
	Contracts []contractRow

	// Proxy 是 prism 自身模块来源（已解析语义），见 moduleSource。
	Proxy moduleSource

	// ContractsMode 表示输入来自 configs/ 契约；否则是纯骨架（go.mod / main.go）。
	ContractsMode bool
}

// moduleSource 是 prism 自身模块的来源，决定「下一步」是否要提示 go get。
type moduleSource struct {
	// Kind："github" 默认 GitHub；"local" 本地目录（go.mod 已写 replace）；"proxy" 模块代理。
	Kind string
	// Value 是本地目录或代理地址。
	Value string
	// Replaced 表示 go.mod 里最终确实带上了 replace（可能是本次写入，也可能是沿用已有）。
	Replaced bool
	// WroteReplace 表示本次执行新写了 replace（用于区分「写入」与「沿用」）。
	WroteReplace bool
}

// newInitReport 新建报告，Proxy 取已解析的来源。
func newInitReport(dir, module, moduleNote string, fresh bool, src moduleSource) *initReport {
	return &initReport{Dir: dir, Module: module, ModuleNote: moduleNote, Fresh: fresh, Proxy: src}
}

// record 记录一个骨架文件的实际动作；path 为绝对路径，渲染时转成相对路径。
func (r *initReport) record(path string, action fileAction) {
	rel := r.rel(path)
	if action == actionCreated {
		r.Created = append(r.Created, rel)
		return
	}
	r.Skipped = append(r.Skipped, rel)
}

// rel 把绝对路径转成相对工程根的路径。
func (r *initReport) rel(path string) string {
	if rel, err := filepath.Rel(r.Dir, path); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(path)
}

// contractRow 是契约摘要的一行。
type contractRow struct {
	// File 是契约文件相对工程根的路径，如 configs/dcps/dcps.client.toml。
	File string
	// Type 是 server / client。
	Type string
	// Proto 是 proto 文件相对工程根的路径。
	Proto string
}

// addContracts 登记契约摘要（路径转成相对工程根）。
func (r *initReport) addContracts(specs []appSpec) {
	r.ContractsMode = true
	for _, s := range specs {
		r.Contracts = append(r.Contracts, contractRow{
			File:  r.rel(s.Source),
			Type:  s.Type,
			Proto: r.rel(s.Proto),
		})
	}
	sort.SliceStable(r.Contracts, func(i, j int) bool { return r.Contracts[i].File < r.Contracts[j].File })
}

// contractHints 返回「写契约」的三行提示（未发现契约时使用）。
func (r *initReport) contractHints() []string {
	return []string{
		"在 configs/<group>/ 下写三个文件（推荐）：",
		"    <group>.proto          消息定义",
		"    <group>.server.toml    server 命令表 + port",
		"    <group>.client.toml    client 命令表 + port + target",
		"  或：prism add <service> --role=server   改用 apps/ 布局",
	}
}

// moduleLines 渲染「模块来源」段落。
func (r *initReport) moduleLines() []string {
	switch r.Proxy.Kind {
	case "local":
		switch {
		case r.Proxy.WroteReplace:
			return []string{"go.mod 已写入 replace → " + r.Proxy.Value, "（由 prism proxy 指定；路径变了要重新设置）"}
		case r.Proxy.Replaced:
			return []string{"go.mod 已有 replace，沿用 → " + r.Proxy.Value, "（由 prism proxy 指定；路径变了要重新设置）"}
		default:
			// go.mod 已存在：不擅自改写别人的文件，只给出离线可用的做法。
			return []string{
				"本地目录 " + r.Proxy.Value,
				"go.mod 已存在，未改写；如需离线可用：go mod edit -replace " + prismImportPath + "=" + r.Proxy.Value,
			}
		}
	case "proxy":
		return []string{
			r.Proxy.Value,
			"请确认 go 使用该代理：go env -w GOPROXY=" + r.Proxy.Value,
		}
	default:
		lines := []string{"默认 GitHub（github.com/lucas-sw/prism）"}
		if local := prismSourceDir(); local != "" {
			lines = append(lines, "如需离线可用：prism proxy "+local)
		}
		return lines
	}
}

// nextSteps 渲染「下一步」。
//
// 两处必须如实：
//   - 目标目录不是当前目录时，第 1 步先 cd 过去，否则后续命令会在错误的目录里执行；
//   - 本地 replace 已就位时不再提示 go get（与 prism proxy 的约定冲突）。
func (r *initReport) nextSteps(extra []string) []string {
	var steps []string
	if cd := r.cdHint(); cd != "" {
		steps = append(steps, cd)
	}
	if !r.ContractsMode {
		steps = append(steps, r.contractHints()...)
		steps = append(steps, "prism gen", "go mod tidy", "prism doc web    打开文档 http://127.0.0.1:8099", "go run .")
		return numbered(steps)
	}
	steps = append(steps, "prism gen    生成协议胶水与四层目录")
	if get := r.dependencyStep(); get != "" {
		steps = append(steps, get)
	}
	steps = append(steps, "go mod tidy")
	steps = append(steps, "prism run    启动", "prism doc web    打开文档 http://127.0.0.1:8099")
	steps = append(steps, extra...)
	return numbered(steps)
}

// cdHint 在目标目录不是当前目录时返回 `cd <dir>` 提示。
func (r *initReport) cdHint() string {
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	if samePath(cwd, r.Dir) {
		return ""
	}
	// 子目录用相对路径更直观；否则用绝对路径，避免多级 cd。
	if rel, err := filepath.Rel(cwd, r.Dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "cd " + filepath.ToSlash(rel)
	}
	return "cd " + r.Dir
}

// dependencyStep 决定是否提示获取 prism 依赖。
//
//   - 本地 replace：go mod tidy 会按 replace 取本地源码，什么都不用做；
//   - 模块代理：GOPROXY 已负责解析，go mod tidy 即可；
//   - 默认 GitHub / GitHub 托管：需要显式 go get 解析依赖。
func (r *initReport) dependencyStep() string {
	if r.Proxy.Replaced || r.Proxy.Kind == "proxy" {
		return ""
	}
	return "go get " + prismImportPath + "@" + dependencyRef(r.Dir)
}

// dependencyRef 给出建议写进 go get 的版本锚点。
//
// 优先级（都要从文件读，不写死）：
//  1. 现有 go.mod 已要求某个 prism 版本 → 用那个版本，重复执行时提示不变；
//  2. 生成的 go.mod 注释行里的 go get 指引 → 用其中写明的版本；
//  3. 都没有 → latest，交给 go 解析最新可用版本。
func dependencyRef(root string) string {
	if v := requiredLine(filepath.Join(root, "go.mod"), prismImportPath); v != "" {
		return v
	}
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "latest"
	}
	return refFromGoModComment(string(data))
}

// refFromGoModComment 从 go.mod 注释里提取 `go get <prism>@<ref>` 的 ref。
func refFromGoModComment(content string) string {
	marker := "go get " + prismImportPath + "@"
	for _, line := range strings.Split(content, "\n") {
		i := strings.Index(line, marker)
		if i < 0 {
			continue
		}
		ref := strings.TrimSpace(line[i+len(marker):])
		if f := strings.IndexAny(ref, " \t"); f >= 0 {
			ref = ref[:f]
		}
		if ref != "" {
			return ref
		}
	}
	return "latest"
}

// requiredLine 返回 go.mod 中 `require <path> <version>` 行的版本号。
func requiredLine(gomodPath, path string) string {
	data, err := os.ReadFile(gomodPath)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[0] == "require" && fields[1] == path {
			return fields[2]
		}
	}
	return ""
}

// hasReplace 判断 go.mod 中是否存在 replace <path> => ...。
func hasReplace(gomodPath, path string) (string, bool) {
	data, err := os.ReadFile(gomodPath)
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) >= 4 && fields[0] == "replace" && fields[1] == path {
			for _, f := range fields[2:] {
				if f != "=>" && !strings.HasPrefix(f, "=>") {
					return f, true
				}
			}
			return "", true
		}
	}
	return "", false
}

// numbered 给步骤编号；带缩进的续行保持原样，不当作独立步骤。
func numbered(steps []string) []string {
	var out []string
	n := 0
	for _, s := range steps {
		if strings.HasPrefix(s, " ") {
			out[len(out)-1] += "\n" + s
			continue
		}
		n++
		out = append(out, fmt.Sprintf("%d) %s", n, s))
	}
	return out
}

// render 输出完整报告。
func (r *initReport) render(w io.Writer, extraSteps []string) {
	title := "✓ 初始化完成"
	if len(r.Created) == 0 {
		title = "✓ 工程已存在（未覆盖任何已有文件）"
	}
	fmt.Fprintln(w, title)
	fmt.Fprintf(w, "  目录    %s\n", r.Dir)
	fmt.Fprintf(w, "  模块    %s\n", r.Module)
	if r.ModuleNote != "" {
		fmt.Fprintf(w, "          %s\n", r.ModuleNote)
	}

	if len(r.Created) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintf(w, "  新创建（%d）：\n", len(r.Created))
		printPaths(w, r.Created)
	}
	if len(r.Skipped) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintf(w, "  已存在（跳过）（%d）：\n", len(r.Skipped))
		printPaths(w, r.Skipped)
	}

	fmt.Fprintln(w)
	fmt.Fprintln(w, "  模块来源：")
	for _, line := range r.moduleLines() {
		fmt.Fprintf(w, "    %s\n", line)
	}

	if len(r.Contracts) > 0 {
		fmt.Fprintf(w, "\n  契约（%d）：\n", len(r.Contracts))
		width := 0
		for _, c := range r.Contracts {
			if n := len([]rune(c.File)); n > width {
				width = n
			}
		}
		for _, c := range r.Contracts {
			fmt.Fprintf(w, "    %-*s  %-6s proto=%s\n", width, c.File, c.Type, c.Proto)
		}
	}

	fmt.Fprintln(w)
	fmt.Fprintln(w, "  下一步：")
	for _, s := range r.nextSteps(extraSteps) {
		for i, line := range strings.Split(s, "\n") {
			if i == 0 {
				fmt.Fprintf(w, "    %s\n", line)
				continue
			}
			fmt.Fprintf(w, "       %s\n", line)
		}
	}
}

// printPaths 打印一组相对路径（单一「已创建」的目录以 / 结尾标注）。
func printPaths(w io.Writer, paths []string) {
	for _, p := range paths {
		fmt.Fprintf(w, "    %s\n", p)
	}
}
