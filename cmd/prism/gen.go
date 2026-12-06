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

	// 清理已删除协议遗留的 api 目录
	if err := pruneStaleAPI(proj, verbose); err != nil {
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
	outDir := filepath.Join(proj.Root, "internal", "api", p.Name)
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
		"-api-package=" + p.APIPkg,
		"-api-file=prism.pb.go",
	}
	if err := runCmd(plugin, genArgs...); err != nil {
		return fmt.Errorf("%s: protoc-gen-prism: %w", p.Name, err)
	}
	if verbose {
		fmt.Printf("[prism] api %s -> internal/api/%s\n", p.Name, p.Name)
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
	// 强制覆盖的生成物
	if err := writeGenerated(filepath.Join(proj.Root, "internal", "p", "prism.go"), renderPrismGo(proj)); err != nil {
		return err
	}
	if err := writeGenerated(filepath.Join(proj.Root, "internal", "app", "run.go"), renderAppRun(proj)); err != nil {
		return err
	}

	// 仅首次生成的骨架
	if err := writeIfAbsent(filepath.Join(proj.Root, "internal", "p", "p.go"), renderPUser()); err != nil {
		return err
	}
	mainSrc := strings.Replace(renderMain(), "<MODULE>", proj.Module, 1)
	if err := writeIfAbsent(filepath.Join(proj.Root, "main.go"), mainSrc); err != nil {
		return err
	}

	for _, s := range sortedServices(proj) {
		apiPath := filepath.Join(proj.Root, "internal", "p", strings.ToLower(s.GoName())+"_api.go")
		if err := writeIfAbsent(apiPath, renderAPIInterface(s)); err != nil {
			return err
		}
		svcDir := filepath.Join(proj.Root, "internal", "service", s.Name)
		if err := os.MkdirAll(svcDir, 0o755); err != nil {
			return err
		}
		svcPath := filepath.Join(svcDir, s.Name+".go")
		if err := writeIfAbsent(svcPath, renderService(proj, s)); err != nil {
			return err
		}
	}

	if err := ensurePrismTOML(proj); err != nil {
		return err
	}
	if err := warnOrphanServices(proj); err != nil {
		return err
	}
	if verbose {
		fmt.Println("[prism] assemble: internal/p, internal/app, main.go, internal/service/*")
	}
	return nil
}

// ensurePrismTOML 为缺失的服务补上运行期配置条目，不覆盖已有值。
func ensurePrismTOML(proj *Project) error {
	path := filepath.Join(proj.Root, "prism.toml")
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	existing := string(data)
	changed := false
	for _, s := range sortedServices(proj) {
		key := "services." + s.Name
		if hasTOMLSection(existing, key) {
			continue
		}
		var b strings.Builder
		b.WriteString("\n[" + key + "]\n")
		if s.Role == "server" {
			b.WriteString("listen = \"127.0.0.1:19000\"\n")
		} else {
			b.WriteString("dial = \"127.0.0.1:19000\"\n")
			b.WriteString("client_id = \"" + s.Name + "-001\"\n")
			b.WriteString("reconnect = \"1s\"\n")
		}
		b.WriteString("timeout = 5\n")
		if s.Cache {
			b.WriteString("cache = \"10m\"\n")
		}
		existing += b.String()
		changed = true
	}
	if !changed {
		return nil
	}
	return writeFile(path, existing)
}

// hasTOMLSection 判断文件中是否存在未被注释的 [section]。
func hasTOMLSection(content, section string) bool {
	want := "[" + section + "]"
	for _, line := range strings.Split(content, "\n") {
		if strings.TrimSpace(line) == want {
			return true
		}
	}
	return false
}

// pruneStaleAPI 删除已移除协议遗留的 internal/api/<old>/ 目录。
func pruneStaleAPI(proj *Project, verbose bool) error {
	apiRoot := filepath.Join(proj.Root, "internal", "api")
	entries, err := os.ReadDir(apiRoot)
	if err != nil {
		return nil
	}
	keep := map[string]bool{}
	for _, p := range proj.Protos {
		keep[p.Name] = true
	}
	for _, e := range entries {
		if !e.IsDir() || keep[e.Name()] {
			continue
		}
		if err := os.RemoveAll(filepath.Join(apiRoot, e.Name())); err != nil {
			return err
		}
		if verbose {
			fmt.Printf("[prism] 清理已移除协议 internal/api/%s\n", e.Name())
		}
	}
	return nil
}

// warnOrphanServices 提示不再属于任何协议的服务目录（不自动删除用户代码）。
func warnOrphanServices(proj *Project) error {
	svcRoot := filepath.Join(proj.Root, "internal", "service")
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
		fmt.Fprintf(os.Stderr, "⚠ 服务 %s 已不在 proto/ 中，保留 internal/service/%s 未删除\n", name, name)
	}
	return nil
}
