package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// scaffoldInit 生成最小工程骨架。
func scaffoldInit(root, module string) error {
	if module == "" {
		return fmt.Errorf("module 不能为空")
	}
	if err := writeIfMissing(filepath.Join(root, "go.mod"), []byte(goModTemplate(module))); err != nil {
		return err
	}
	if err := writeGeneratedTemplate(filepath.Join(root, "main.go"), "main.go.tmpl", newMainVM(&Project{Module: module})); err != nil {
		return err
	}
	if err := writeIfMissing(filepath.Join(root, "prism.toml"), []byte(initialPrismTOML)); err != nil {
		return err
	}
	proj := &Project{Root: root, Module: module}
	if err := writeCommon(proj); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(root, "apps"), 0o755); err != nil {
		return err
	}
	fmt.Printf("✓ 已初始化工程 %s\n", module)
	fmt.Println("  下一步: prism add <service> --role=server")
	return nil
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
func goModTemplate(module string) string {
	return fmt.Sprintf(`module %s

go 1.21

require (
	github.com/BurntSushi/toml v1.5.0
	github.com/lucas-sw/prism v0.1.0
	google.golang.org/protobuf v1.31.0
)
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
	if err := writeGeneratedTemplate(filepath.Join(appDir, "controller", "controller.go"), "controller.go.tmpl", newControllerVM(proj, svc)); err != nil {
		return err
	}
	fmt.Printf("✓ 已创建服务 apps/%s/\n", name)
	if baseProto != "" {
		fmt.Printf("  复用协议 apps/%s/proto\n", baseProto)
	}
	fmt.Println("  下一步: 编辑协议与契约，然后执行 prism gen")
	return nil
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

// initialPrismTOML 是工程级运行期配置模板。
const initialPrismTOML = `# 运行期配置：日志与各服务地址。服务条目由 prism gen 维护，可按需修改。

[log]
level = "info"

# 每个服务一节；派生实例用 proto = "<base>" 复用协议
# [services.ceis]
# listen = "127.0.0.1:19100"
# timeout = 5
# cache = "10m"
`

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
		if hasTOMLSection(existing, "services."+s.Name) {
			continue
		}
		var b strings.Builder
		b.WriteString("\n[services." + s.Name + "]\n")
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
