package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// generate 是 gen 命令的编排入口：扫描 → 协议生成 → 装配 → 隔离检查。
func generate(root string, verbose bool) error {
	proj, err := Discover(root)
	if err != nil {
		return err
	}
	if len(proj.Protos) == 0 {
		return errors.New("apps/ 下没有找到协议目录，先执行 prism add <name>")
	}
	if verbose {
		fmt.Printf("[prism] module=%s protos=%d services=%d\n", proj.Module, len(proj.Protos), len(proj.Services))
	}

	// ① 协议胶水：apps/<proto>/proto/（含派生角色的角色专属胶水）
	for _, p := range proj.Protos {
		if err := genProtoAPIs(proj, p, verbose); err != nil {
			return err
		}
	}

	// ② 四层目录：apps/<app>/{controller/<group>,service/<group>,api.go,app_gen.go}
	if err := genAppLayers(proj, verbose); err != nil {
		return err
	}

	// ③ 跨服契约感知：apps/<svc>/api/*.go 中是否存在 type API interface
	apiSet, err := detectCrossServiceAPIs(proj)
	if err != nil {
		return err
	}

	// ④ 装配层（100% 生成）：internal/gen/{p,app}
	if err := writeNamespace(proj, apiSet); err != nil {
		return err
	}

	// ⑤ 脚手架补全（仅首次）：main.go / internal/common / apps/*/app.go / controller
	if err := ensureScaffold(proj); err != nil {
		return err
	}
	if err := ensurePrismTOML(proj); err != nil {
		return err
	}
	warnOrphanApps(proj)

	// ⑥ 隔离红线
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

// writeNamespace 渲染 internal/gen 下的全局生成物。
func writeNamespace(proj *Project, apiSet map[string]bool) error {
	pSrc, err := render("prism.go.tmpl", newPrismVM(proj, apiSet))
	if err != nil {
		return err
	}
	if err := writeIfChanged(filepath.Join(proj.Root, "internal", "gen", "p", "prism.go"), pSrc); err != nil {
		return err
	}
	runSrc, err := render("run.go.tmpl", newRunVM(proj, apiSet))
	if err != nil {
		return err
	}
	return writeIfChanged(filepath.Join(proj.Root, "internal", "gen", "app", "run.go"), runSrc)
}

// ensureScaffold 补齐仅首次生成的脚手架文件。
func ensureScaffold(proj *Project) error {
	if err := writeGeneratedTemplate(filepath.Join(proj.Root, "main.go"), "main.go.tmpl", newMainVM(proj)); err != nil {
		return err
	}
	if err := writeCommon(proj); err != nil {
		return err
	}
	for _, s := range sortedServices(proj) {
		appDir := filepath.Join(proj.Root, "apps", s.Name)
		if err := writeGeneratedTemplate(filepath.Join(appDir, "app.go"), "app.go.tmpl", newAppVM(proj, s)); err != nil {
			return err
		}
		// controller/<group>/ 由四层生成负责，这里不再产出单文件 controller。
	}
	return nil
}

// genProtoAPIs 生成一个协议的胶水：基础角色 + 所有派生角色（同 proto 多角色）。
func genProtoAPIs(proj *Project, p Proto, verbose bool) error {
	descPath, err := runProtoc(proj, p)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(descPath) }()

	if err := runPlugin(proj, pluginArgs{
		Descriptor: descPath, Config: p.TOMLFile, Role: p.Role,
		Out: p.ProtoDir, APIPkg: p.PkgName, APIFile: p.Name + "_prism.go",
	}); err != nil {
		return fmt.Errorf("%s: protoc-gen-prism: %w", p.Name, err)
	}
	if verbose {
		fmt.Printf("[prism] api %s -> apps/%s/proto/%s_prism.go\n", p.Name, p.Name, p.Name)
	}

	// 派生角色：基础协议角色相反，生成引用基础消息包的角色专属胶水
	for _, s := range sortedServices(proj) {
		if !s.SeparateGlue || s.Proto != p.Name {
			continue
		}
		outDir := filepath.Join(proj.Root, "apps", s.Name, "proto")
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			return err
		}
		ref := proj.ProtoRefOf(s)
		if err := runPlugin(proj, pluginArgs{
			Descriptor: descPath, Config: p.TOMLFile, Role: s.Role,
			Out: outDir, APIPkg: ref.PkgName, APIFile: s.Name + "_prism.go",
			MsgImport: proj.Module + "/apps/" + p.Name + "/proto", MsgAlias: p.PkgName,
		}); err != nil {
			return fmt.Errorf("%s: protoc-gen-prism: %w", s.Name, err)
		}
		if verbose {
			fmt.Printf("[prism] api %s(%s) -> apps/%s/proto/%s_prism.go\n", s.Name, s.Role, s.Name, s.Name)
		}
	}
	return nil
}

// runProtoc 生成 descriptor（.pb.go 同时落到 apps/<proto>/proto）。
func runProtoc(proj *Project, p Proto) (string, error) {
	descPath := filepath.Join(os.TempDir(), fmt.Sprintf("prism-%s-%d.desc", p.Name, os.Getpid()))
	args := []string{
		"-I", filepath.Dir(p.ProtoFile),
		"--go_out=" + proj.Root,
		"--go_opt=module=" + proj.Module,
		"--descriptor_set_out=" + descPath,
		"--include_imports",
		p.ProtoFile,
	}
	if err := runCmd("protoc", args...); err != nil {
		return "", fmt.Errorf("%s: protoc: %w", p.Name, err)
	}
	return descPath, nil
}

// pluginArgs 是 protoc-gen-prism 的调用参数。
type pluginArgs struct {
	Descriptor, Config, Role, Out, APIPkg, APIFile string
	MsgImport, MsgAlias                            string
	// Layers 模式：生成四层目录到 Out。
	Layers      bool
	AppName     string
	AppPackage  string
	ProtoImport string
}

// runPlugin 调用 protoc-gen-prism。
func runPlugin(proj *Project, a pluginArgs) error {
	plugin, err := findPlugin(proj.Root)
	if err != nil {
		return err
	}
	args := []string{
		"-descriptor=" + a.Descriptor,
		"-config=" + a.Config,
		"-role=" + a.Role,
		"-out=" + a.Out,
		"-module=" + proj.Module,
		"-api-only",
		"-api-package=" + a.APIPkg,
		"-api-file=" + a.APIFile,
	}
	if a.MsgImport != "" {
		args = append(args, "-api-msg-import="+a.MsgImport, "-api-msg-alias="+a.MsgAlias)
	}
	if a.Layers {
		args = append(args, "-layers", "-app="+a.AppName, "-proto-import="+a.ProtoImport)
	}
	return runCmd(plugin, args...)
}

// findPlugin 定位 protoc-gen-prism：优先仓库内 .bin，其次 PATH。
func findPlugin(root string) (string, error) {
	for _, cand := range []string{filepath.Join(root, ".bin", "protoc-gen-prism"), "protoc-gen-prism"} {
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

// warnOrphanApps 提示不再属于工程的服务目录（不删除用户代码）。
func warnOrphanApps(proj *Project) {
	entries, err := os.ReadDir(filepath.Join(proj.Root, "apps"))
	if err != nil {
		return
	}
	keep := map[string]bool{}
	for _, s := range proj.Services {
		keep[s.Name] = true
	}
	for _, e := range entries {
		if e.IsDir() && !keep[e.Name()] {
			fmt.Fprintf(os.Stderr, "⚠ 服务 %s 已不在工程中，保留 apps/%s 未删除\n", e.Name(), e.Name())
		}
	}
}

// genAppLayers 为每个服务生成四层目录。
func genAppLayers(proj *Project, verbose bool) error {
	for _, s := range sortedServices(proj) {
		var pr Proto
		found := false
		for _, p := range proj.Protos {
			if p.Name == s.Proto {
				pr, found = p, true
				break
			}
		}
		if !found {
			continue
		}
		descPath, err := runProtoc(proj, pr)
		if err != nil {
			return err
		}
		err = runPlugin(proj, pluginArgs{
			Descriptor:  descPath,
			Config:      pr.TOMLFile,
			Role:        s.Role,
			Out:         filepath.Join(proj.Root, "apps", s.Name),
			Layers:      true,
			AppName:     s.Name,
			AppPackage:  appPkgName(filepath.Join(proj.Root, "apps", s.Name), s.Name),
			ProtoImport: proj.Module + "/apps/" + pr.Name + "/proto",
			// 派生实例（--proto）角色可能与基础协议声明相反：
			// 传 MsgImport 让生成器接受对侧角色，复用基础协议的消息包。
			MsgImport: msgImportFor(proj, pr, s),
			MsgAlias:  pr.PkgName,
		})
		_ = os.Remove(descPath)
		if err != nil {
			return fmt.Errorf("%s: 四层生成: %w", s.Name, err)
		}
		if verbose {
			fmt.Printf("[prism] layers %s(%s) -> apps/%s\n", s.Name, s.Role, s.Name)
		}
	}
	return nil
}

// appPkgName 取 app.go 中已有的 package 声明，保证生成文件与装配壳同包。
// app.go 缺失或未声明时回退到目录名的合法化形式。
func appPkgName(appDir, fallback string) string {
	data, err := os.ReadFile(filepath.Join(appDir, "app.go"))
	if err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "package ") {
				if name := strings.TrimSpace(strings.TrimPrefix(line, "package ")); name != "" {
					return name
				}
			}
		}
	}
	s := strings.ToLower(fallback)
	s = strings.ReplaceAll(s, "_", "")
	return strings.ReplaceAll(s, "-", "")
}

// msgImportFor 在派生实例角色与基础协议相反时返回基础协议的消息包路径，
// 让生成器允许生成对侧角色；同角色或自有协议时返回空串。
func msgImportFor(proj *Project, pr Proto, s Service) string {
	if s.Name == pr.Name || s.Role == pr.Role {
		return ""
	}
	return proj.Module + "/apps/" + pr.Name + "/proto"
}
