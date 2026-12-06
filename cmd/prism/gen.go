package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// generate 是 gen 命令的编排入口：Discover → ProtoGen → Assemble → Check。
func generate(root string, verbose bool) error {
	proj, err := Discover(root)
	if err != nil {
		return err
	}
	if len(proj.Protos) == 0 {
		return errors.New("proto/ 下没有找到协议目录，先执行 prism add <name>")
	}
	if verbose {
		fmt.Printf("[prism] module=%s protos=%d services=%d\n", proj.Module, len(proj.Protos), len(proj.Services))
	}

	// ② ProtoGen：每个协议生成 internal/api/<proto>/
	for _, p := range proj.Protos {
		if err := genProtoAPI(proj, p, verbose); err != nil {
			return err
		}
	}

	// ③ Assemble：渲染 p / app / main / service / api 接口
	if err := assemble(proj, verbose); err != nil {
		return err
	}

	// ④ Check：架构隔离红线
	violations, err := checkIsolation(proj.Root)
	if err != nil {
		return err
	}
	if len(violations) > 0 {
		for _, v := range violations {
			fmt.Fprintln(os.Stderr, "✗", v)
		}
		return fmt.Errorf("共 %d 处违反服务隔离红线", len(violations))
	}
	fmt.Printf("✓ 生成完成：%d 个协议、%d 个服务\n", len(proj.Protos), len(proj.Services))
	return nil
}

// genProtoAPI 调用 protoc 与 protoc-gen-prism 生成单个协议的 api 包。
func genProtoAPI(proj *Project, p Proto, verbose bool) error {
	outDir := filepath.Join(proj.Root, "apps", p.Name, "proto")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	plugin, err := findPlugin(proj.Root)
	if err != nil {
		return err
	}
	descPath := filepath.Join(os.TempDir(), fmt.Sprintf("prism-%s-%d.desc", p.Name, os.Getpid()))
	defer func() { _ = os.Remove(descPath) }()

	// protoc 生成消息类型
	protocArgs := []string{
		"-I", filepath.Dir(p.ProtoFile),
		"--go_out=" + proj.Root,
		"--go_opt=module=" + proj.Module,
		"--descriptor_set_out=" + descPath,
		"--include_imports",
		p.ProtoFile,
	}
	if err := runCmd("protoc", protocArgs...); err != nil {
		return fmt.Errorf("%s: protoc: %w", p.Name, err)
	}

	// protoc-gen-prism 生成协议胶水（合并为单个 prism.pb.go）
	genArgs := []string{
		"-descriptor=" + descPath,
		"-config=" + p.TOMLFile,
		"-role=" + p.Role,
		"-out=" + outDir,
		"-module=" + proj.Module,
		"-api-only",
		"-api-package=" + p.PkgName,
		"-api-file=" + p.Name + "_prism.go",
	}
	if err := runCmd(plugin, genArgs...); err != nil {
		return fmt.Errorf("%s: protoc-gen-prism: %w", p.Name, err)
	}
	if verbose {
		fmt.Printf("[prism] api %s -> apps/%s/proto/%s_prism.go\n", p.Name, p.Name, p.Name)
	}
	return nil
}

// findPlugin 定位 protoc-gen-prism：优先仓库内 .bin，其次 PATH。
func findPlugin(root string) (string, error) {
	for _, cand := range []string{
		filepath.Join(root, ".bin", "protoc-gen-prism"),
		"protoc-gen-prism",
	} {
		if cand == "protoc-gen-prism" {
			if path, err := exec.LookPath(cand); err == nil {
				return path, nil
			}
			continue
		}
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand, nil
		}
	}
	return "", errors.New("找不到 protoc-gen-prism：请先运行 make plugin，或 go install github.com/lucas-sw/prism/cmd/protoc-gen-prism@latest")
}

// runCmd 执行命令并附带输出。
func runCmd(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w\n%s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// assemble 渲染全部生成物与用户骨架。
func assemble(proj *Project, verbose bool) error {
	// 跨服接口由 AST 感知：internal/p 下存在 <Title>API 才暴露 API 字段
	apiSet, err := detectCrossServiceAPIs(proj)
	if err != nil {
		return err
	}

	// 仅首次生成（先落盘，后续 AST 检测才能看到用户钩子）
	if err := writeIfAbsent(filepath.Join(proj.Root, "main.go"), renderMain(proj.Module)); err != nil {
		return err
	}
	if err := writeIfAbsent(filepath.Join(proj.Root, "internal", "p", "api.go"), renderAPIOverview()); err != nil {
		return err
	}

	// 可选生命周期钩子（initUser/closeUser 或 OnInit/OnClose）
	hooks, err := detectPHooks(proj)
	if err != nil {
		return err
	}

	// 强制覆盖的生成物
	if err := writeGenerated(filepath.Join(proj.Root, "internal", "p", "prism.go"), renderPrismGo(proj, apiSet, hooks)); err != nil {
		return err
	}
	if err := writeGenerated(filepath.Join(proj.Root, "internal", "app", "run.go"), renderAppRun(proj, apiSet)); err != nil {
		return err
	}

	// 仅首次生成
	for _, s := range sortedServices(proj) {
		appPath := filepath.Join(proj.Root, "apps", s.Name, "app.go")
		if err := writeIfAbsent(appPath, renderAppGo(proj, s)); err != nil {
			return err
		}
	}

	if err := ensurePrismTOML(proj); err != nil {
		return err
	}
	if err := warnOrphanApps(proj); err != nil {
		return err
	}
	if verbose {
		fmt.Println("[prism] assemble: internal/p, internal/app, main.go, apps/*/app.go")
	}
	return nil
}

// warnOrphanApps 提示不再属于任何协议的服务目录（不自动删除用户代码）。
func warnOrphanApps(proj *Project) error {
	svcRoot := filepath.Join(proj.Root, "apps")
	entries, err := os.ReadDir(svcRoot)
	if err != nil {
		return nil
	}
	keep := map[string]bool{}
	for _, s := range proj.Services {
		keep[s.Name] = true
	}
	var orphans []string
	for _, e := range entries {
		if e.IsDir() && !keep[e.Name()] {
			orphans = append(orphans, e.Name())
		}
	}
	sort.Strings(orphans)
	for _, name := range orphans {
		fmt.Fprintf(os.Stderr, "⚠ 服务 %s 已不在工程中，保留 apps/%s 未删除\n", name, name)
	}
	return nil
}
