package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// scaffoldInit 生成最小工程骨架。
//
// 行为约定：
//   - 所有文件均为「仅首次」写入，已存在的文件绝不覆盖；
//   - 输出真实目标目录的绝对路径，明确告诉用户工程创建在哪里；
//   - 已存在 go.mod 时以文件中的 module 为准，并如实报告「已存在 / 跳过」，
//     不再无条件谎报「已初始化」。
func scaffoldInit(root, module string, hasContracts bool) error {
	if module == "" {
		return fmt.Errorf("module 不能为空")
	}

	// 先确定目标目录，便于把「创建到哪儿」说清楚。
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = root
	}
	existed := fileExists(filepath.Join(abs, "go.mod"))
	if existed {
		// 已初始化过：以现有 go.mod 的 module 为准，避免输出与实际不一致。
		if cur, err := readModule(abs); err == nil && cur != "" {
			if module != cur {
				fmt.Printf("! 目录已有 go.mod（module %s），忽略本次参数 %q\n", cur, module)
			}
			module = cur
		}
	}

	// go.mod 的 prism 模块来源由 `prism proxy` 决定：
	//   - 未设置：默认 GitHub（不写 replace）
	//   - 本地目录：写入 replace，适合内网离线
	//   - 模块代理地址：保持 require，由 GOPROXY 负责拉取
	// 这里刻意不内置任何具体代理地址。
	goMod := []byte(goModTemplate(module))
	proxySrc, proxyErr := loadProxy()
	if proxyErr != nil {
		fmt.Fprintf(os.Stderr, "! 读取 proxy 配置失败（按默认 GitHub 处理）：%v\n", proxyErr)
		proxySrc = ""
	}
	switch {
	case proxySrc == "":
		// 默认 GitHub，不需要 replace
	case isLocalDir(proxySrc):
		goMod = append(goMod, []byte("\n// 由 `prism proxy` 指定：使用本地 prism 源码\nreplace github.com/lucas-sw/prism => "+proxySrc+"\n")...)
	}
	if err := writeIfMissing(filepath.Join(root, "go.mod"), goMod); err != nil {
		return err
	}
	if err := writeGeneratedTemplate(filepath.Join(root, "main.go"), "main.go.tmpl", newMainVM(&Project{Module: module})); err != nil {
		return err
	}
	proj := &Project{Root: root, Module: module}
	if err := writeCommon(proj); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(root, "apps"), 0o755); err != nil {
		return err
	}
	// configs/ 是推荐的输入入口：一个协议一个目录。
	if err := os.MkdirAll(filepath.Join(root, "configs"), 0o755); err != nil {
		return err
	}

	if existed {
		fmt.Printf("✓ 工程已存在，未覆盖任何已有文件：%s\n", abs)
		fmt.Printf("  module  %s\n", module)
	} else {
		fmt.Printf("✓ 已初始化工程 %s\n", module)
		fmt.Printf("  位置    %s\n", abs)
	}
	fmt.Println()
	fmt.Println("  已创建：")
	fmt.Println("    go.mod / main.go")
	fmt.Println("    internal/common/{consts,vars,errors,utils}.go")
	fmt.Println("    apps/                                    ← 服务将放在这里")
	switch {
	case proxySrc == "":
		fmt.Println()
		fmt.Println("  模块来源：默认 GitHub（github.com/lucas-sw/prism）")
		if local := prismSourceDir(); local != "" {
			fmt.Printf("            如需离线可用：prism proxy %s\n", local)
		}
	case isLocalDir(proxySrc):
		fmt.Println()
		fmt.Printf("  模块来源：go.mod 已写入 replace → %s\n", proxySrc)
		fmt.Println("            （由 prism proxy 指定；路径变了要重新设置）")
	default:
		fmt.Println()
		fmt.Printf("  模块来源：%s\n", proxySrc)
		fmt.Printf("            请确认 go 使用该代理：go env -w GOPROXY=%s\n", proxySrc)
	}
	fmt.Println()
	fmt.Println("  下一步：")
	if hasContracts {
		fmt.Println("    1) prism gen                            生成协议胶水与四层目录")
		fmt.Println("    2) go mod tidy                          拉取依赖")
		fmt.Println("    3) go get github.com/lucas-sw/prism@v0.1.1   解析 prism 依赖（首次）")
		fmt.Println("    4) prism run                            启动")
		return nil
	}
	fmt.Println("    1) 在 configs/<group>/ 下写三个文件（推荐）：")
	fmt.Println("         <group>.proto          消息定义")
	fmt.Println("         <group>.server.toml   server 命令表 + port")
	fmt.Println("         <group>.client.toml   client 命令表 + port + target")
	fmt.Println("       或：prism add <service> --role=server   改用 apps/ 布局")
	fmt.Println("    2) prism gen                            生成协议胶水与四层目录")
	fmt.Println("    3) go get github.com/lucas-sw/prism@v0.0.3   解析 prism 依赖（首次）")
	fmt.Println("    4) prism doc web                        打开文档 http://127.0.0.1:8099")
	fmt.Println("    5) go run .                             启动")
	return nil
}

// fileExists 判断路径是否已存在。
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// writeCommon 生成 internal/common 四个基础文件（仅首次）。
func writeCommon(proj *Project) error {
	dir := filepath.Join(proj.Root, "internal", "common")
	pages := map[string]string{
		"consts.go": "common_consts.go.tmpl",
		"vars.go":   "common_vars.go.tmpl",
		"errors.go": "common_errors.go.tmpl",
		"utils.go":  "common_utils.go.tmpl",
	}
	for file, tmplName := range pages {
		if err := writeGeneratedTemplate(filepath.Join(dir, file), tmplName, newCommonVM(proj)); err != nil {
			return err
		}
	}
	return nil
}

// goModTemplate 生成初始 go.mod。
// goModTemplate 生成初始 go.mod。
//
// prism 自身不写死版本号：让用户按需解析（见 scaffoldInit 的提示），
// 避免脚手架生成的工程被钉在某个旧版本上。
func goModTemplate(module string) string {
	return fmt.Sprintf(`module %s

go 1.21

require (
	github.com/BurntSushi/toml v1.5.0
	google.golang.org/protobuf v1.31.0
)

// prism 依赖由 go get 解析（仓库未打 tag，不能写死版本）：
//   go get github.com/lucas-sw/prism@v0.0.3
`, module)
}

// scaffoldAdd 创建服务目录（普通服务含 proto/，派生服务复用 base 协议）。
func scaffoldAdd(root, name, role string, cache bool, addr, baseProto string) error {
	if name == "" || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("服务名 %q 非法", name)
	}
	module, err := readModule(root)
	if err != nil {
		return err
	}
	appDir := filepath.Join(root, "apps", name)
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		return err
	}
	proj := &Project{Root: root, Module: module}

	if baseProto != "" {
		if _, err := os.Stat(filepath.Join(root, "apps", baseProto, "proto")); err != nil {
			return fmt.Errorf("派生服务需要先存在协议目录 apps/%s/proto", baseProto)
		}
		if err := registerDerivedService(root, name, baseProto, role, addr); err != nil {
			return err
		}
	} else {
		protoDir := filepath.Join(appDir, "proto")
		if err := os.MkdirAll(protoDir, 0o755); err != nil {
			return err
		}
		if err := writeGeneratedTemplate(filepath.Join(protoDir, name+".proto"), "proto.go.tmpl", newProtoVM(proj, name)); err != nil {
			return err
		}
		if err := writeGeneratedTemplate(filepath.Join(protoDir, name+".toml"), "service.toml.tmpl", newTomlVM(proj, name, role, cache, addr)); err != nil {
			return err
		}
	}

	// 重新 Discover 后渲染 app.go / controller.go
	proj, err = Discover(root)
	if err != nil {
		return err
	}
	svc, ok := findService(proj, name)
	if !ok {
		return fmt.Errorf("服务 %s 未被识别（检查 apps/%s/proto 是否存在）", name, name)
	}
	if svc.SeparateGlue {
		// 派生实例角色与基础协议相反：需要自己的角色专属胶水目录
		if err := os.MkdirAll(filepath.Join(appDir, "proto"), 0o755); err != nil {
			return err
		}
	}
	if err := writeGeneratedTemplate(filepath.Join(appDir, "app.go"), "app.go.tmpl", newAppVM(proj, svc)); err != nil {
		return err
	}
	appAbs := appDir
	if abs, err := filepath.Abs(appDir); err == nil {
		appAbs = abs
	}
	fmt.Printf("✓ 已创建服务 %s\n", name)
	fmt.Printf("  位置    %s\n", appAbs)
	if baseProto != "" {
		fmt.Printf("  复用协议 apps/%s/proto\n", baseProto)
	}
	fmt.Println()
	fmt.Println("  下一步：")
	fmt.Printf("    1) 编辑 apps/%s/proto/%s.{proto,toml}   定义消息与命令号\n", name, name)
	if baseProto == "" {
		fmt.Printf("    2) go mod edit -replace github.com/lucas-sw/prism=%s\n", prismModuleDir())
		fmt.Println("       go mod tidy                         首次需补依赖")
	}
	fmt.Printf("    4) 编辑 apps/%s/service/<group>/service.go   实现业务（prism gen 后生成）\n", name)
	return nil
}

// prismSourceDir 返回可用的本机 prism 源码目录（含 go.mod）；定位不到时返回空串。
// 用于在 go.mod 中自动写入 replace，规避内网无法访问模块代理的问题。
func prismSourceDir() string {
	dir := prismModuleDir()
	if dir == "" || !filepath.IsAbs(dir) {
		return ""
	}
	if !fileExists(filepath.Join(dir, "go.mod")) {
		return ""
	}
	return dir
}

// prismModuleDir 返回本 CLI 所在的 prism 源码目录，用于提示 replace 指令。
// 通过 go install 安装时无法得知源码位置，此时给出占位说明。
func prismModuleDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "<path-to-prism>"
	}
	// 本仓库约定的本地二进制位置是 <repo>/.bin/prism。
	dir := filepath.Dir(exe)
	if filepath.Base(dir) == ".bin" {
		if repo, err := filepath.Abs(filepath.Dir(dir)); err == nil {
			return repo
		}
	}
	return "<path-to-prism>"
}

// findService 按名称查找服务。
func findService(proj *Project, name string) (Service, bool) {
	for _, s := range proj.Services {
		if s.Name == name {
			return s, true
		}
	}
	return Service{}, false
}

// registerDerivedService 把派生服务写入 prism.toml 的 [services.<alias>]。
func registerDerivedService(root, name, base, role, addr string) error {
	path := filepath.Join(root, "prism.toml")
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	content := string(data)
	if hasTOMLSection(content, "services."+name) {
		return nil
	}
	if addr == "" {
		if role == "client" {
			addr = "127.0.0.1:19200"
		} else {
			addr = "127.0.0.1:19100"
		}
	}
	var b strings.Builder
	b.WriteString("\n[services." + name + "]\n")
	b.WriteString("proto = \"" + base + "\"\n")
	b.WriteString("role = \"" + role + "\"\n")
	if role == "server" {
		b.WriteString("listen = \"" + addr + "\"\n")
	} else {
		b.WriteString("dial = \"" + addr + "\"\n")
		b.WriteString("client_id = \"" + name + "-001\"\n")
		b.WriteString("reconnect = \"1s\"\n")
	}
	b.WriteString("timeout = 5\n")
	return writeFile(path, []byte(content+b.String()))
}

// ensurePrismTOML 为缺失的服务补上运行期配置条目，不覆盖已有值。
func ensurePrismTOML(proj *Project) error {
	path := filepath.Join(proj.Root, "prism.toml")
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	existing := string(data)
	if existing == "" {
		// 首次创建：写一个最小可用的头部，[log] 缺省为 info。
		existing = "# 运行期配置：日志与各服务地址。\n\n[log]\nlevel = \"info\"\n"
	}
	changed := false
	for _, s := range sortedServices(proj) {
		if hasTOMLSection(existing, "services."+s.Name) {
			continue
		}
		var b strings.Builder
		b.WriteString("\n[services." + s.Name + "]\n")
		// 优先沿用契约 [service].addr（即 prism add --addr 的取值），
		// 未声明时才回落到按角色的默认地址，避免 --addr 被静默丢弃。
		addr := s.Addr
		if addr == "" {
			addr = "127.0.0.1:19000"
		}
		if s.Role == "server" {
			b.WriteString("listen = \"" + addr + "\"\n")
		} else {
			b.WriteString("dial = \"" + addr + "\"\n")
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
	return writeFile(path, []byte(existing))
}

// writeGeneratedTemplate 渲染模板并按「仅首次」写入。
func writeGeneratedTemplate(path, tmplName string, data any) error {
	content, err := render(tmplName, data)
	if err != nil {
		return err
	}
	return writeIfMissing(path, content)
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
