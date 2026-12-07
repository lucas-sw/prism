package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// generate 是 gen 命令的编排入口。
//
// 输入有两种来源，优先 config/：
//   - config/ 下有多 TOML 契约时，以它为准（协议产物落 protocol/<proto>/）
//   - 否则回退到扫描 apps/<svc>/proto/（兼容既有工程）
func generate(root string, verbose bool) error {
	proj, err := projectForGen(root, verbose)
	if err != nil {
		return err
	}
	if len(proj.Protos) == 0 {
		return errors.New("未找到协议：请在 configs/ 下放置契约，或先执行 prism add <name>")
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
	// configs 模式下运行期配置由契约承载，不生成根目录 prism.toml。
	if !proj.ConfigsMode {
		if err := ensurePrismTOML(proj); err != nil {
			return err
		}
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

// genProtoAPIs 生成一个协议的胶水。
//
// 一份协议可能同时存在 server 与 client 两端：生成器一次只接受一个 role，
// 因此按用到该协议的 app 逐个生成，各自落到独立文件。
func genProtoAPIs(proj *Project, p Proto, verbose bool) error {
	descPath, err := runProtoc(proj, p)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(descPath) }()

	// 收集本协议出现的全部角色。
	roleSet := map[string]bool{}
	for _, s := range proj.Services {
		if s.Proto == p.Name && !s.SeparateGlue {
			roleSet[s.Role] = true
		}
	}
	if len(roleSet) == 0 {
		roleSet[p.Role] = true
	}
	roles := make([]string, 0, len(roleSet))
	for _, r := range []string{"server", "client"} {
		if roleSet[r] {
			roles = append(roles, r)
		}
	}

	// 一次传入全部 role：生成器会把两端的胶水合并进同一个 package，
	// 避免同包重复声明。
	apiFile := p.Name + "_prism.go"
	if err := runPlugin(proj, pluginArgs{
		Descriptor: descPath, Config: p.TOMLFile, Role: strings.Join(roles, ","),
		Out: p.ProtoDir, APIPkg: p.PkgName, APIFile: apiFile,
	}); err != nil {
		return fmt.Errorf("%s(%s): protoc-gen-prism: %w", p.Name, strings.Join(roles, ","), err)
	}
	if verbose {
		fmt.Printf("[prism] api %s(%s) -> %s/%s\n", p.Name, strings.Join(roles, "+"), p.ProtoDir, apiFile)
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
	// 先做 proto 级预检：protoc-gen-go 对缺 go_package 的报错很难懂，
	// 且此时已产生部分产物。在这里拦住更直接。
	if err := precheckProto(p); err != nil {
		return "", err
	}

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
		routeTOML := pr.TOMLFile
		if s.RouteTOML != "" {
			routeTOML = s.RouteTOML
		}
		err = runPlugin(proj, pluginArgs{
			Descriptor: descPath,
			Config:     routeTOML,
			Role:       s.Role,
			Out:        filepath.Join(proj.Root, "apps", s.Name),
			Layers:     true,
			AppName:    s.Name,
			AppPackage: appPkgName(filepath.Join(proj.Root, "apps", s.Name), s.Name),
			// 四层生成的 controller 需要胶水包里的 Cmd* 常量与 Handler 接口；
			// 双端协议时胶水在子包，故用 ProtoRefOf 的结果。
			ProtoImport: proj.ProtoRefOf(Service{Name: s.Name, Proto: pr.Name, Role: s.Role}).ImportPath,
			// 信封适配器直接读写 pb.Packet，必须 import 消息包本身。
			MsgImport: protoImportOf(proj, pr),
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

// projectForGen 选择生成输入：优先 config/ 契约，其次 apps/ 扫描。
func projectForGen(root string, verbose bool) (*Project, error) {
	cfgDir := filepath.Join(root, "configs")
	specs, err := loadAppSpecs(cfgDir)
	if err != nil {
		return nil, err
	}
	if len(specs) > 0 {
		if err := validateAppSpecs(specs); err != nil {
			return nil, err
		}
		proj, err := projectFromConfig(root, cfgDir)
		if err != nil {
			return nil, err
		}
		if verbose {
			fmt.Printf("[prism] 从 configs/ 读取 %d 份契约\n", len(specs))
		}
		return proj, nil
	}
	return Discover(root)
}

// precheckProto 在调用 protoc 之前检查 .proto 的必要声明。
func precheckProto(p Proto) error {
	data, err := os.ReadFile(p.ProtoFile)
	if err != nil {
		return fmt.Errorf("[gen:proto] 读取 %s 失败: %w -> Hint: 检查文件权限与路径", p.ProtoFile, err)
	}
	src := string(data)
	if !strings.Contains(src, "option go_package") {
		return fmt.Errorf(
			"[gen:proto] %s 缺少 option go_package -> Hint: 加上 option go_package = \"<module>/protocol/%s;%spb\"",
			filepath.Base(p.ProtoFile), p.Name, p.Name)
	}
	return nil
}
