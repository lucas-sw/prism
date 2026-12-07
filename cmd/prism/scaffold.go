package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// prismImportPath 是 prism 自身的 Go 模块路径（业务工程的依赖）。
//
// 终端里所有「获取 prism 依赖」的提示都从这里拼，避免各处写死不同版本或路径。
const prismImportPath = "github.com/lucas-sw/prism"

// scaffoldFile 是一个骨架文件：相对工程根的路径 + 模板 + 渲染数据。
type scaffoldFile struct {
	// rel 是相对工程根目录的路径，同时用于写盘与终端输出。
	rel     string
	tmpl    string
	data    any
	comment string
}

// scaffoldPlan 返回 init 与 gen 共用的「仅首次生成」文件计划。
//
// 两者必须共用同一份计划：init 决定写入哪些文件，gen 补齐同一批文件；
// 任何一边单独增删文件都会让「init 之后能直接 gen」的假设失效。
func scaffoldPlan(proj *Project) []scaffoldFile {
	files := []scaffoldFile{
		{rel: "main.go", tmpl: "main.go.tmpl", data: newMainVM(proj)},
	}
	pages := []struct{ rel, tmpl string }{
		{"internal/common/consts.go", "common_consts.go.tmpl"},
		{"internal/common/vars.go", "common_vars.go.tmpl"},
		{"internal/common/errors.go", "common_errors.go.tmpl"},
		{"internal/common/utils.go", "common_utils.go.tmpl"},
	}
	vm := newCommonVM(proj)
	for _, p := range pages {
		files = append(files, scaffoldFile{rel: p.rel, tmpl: p.tmpl, data: vm})
	}
	return files
}

// applyScaffold 落盘骨架文件并记录每个文件的实际动作。
//
// 已存在的文件一律保留（仅首次），并记成「已存在（跳过）」，
// 由调用方原样打印——不在「未覆盖」的同时声称「已创建」。
func applyScaffold(proj *Project, rep *initReport) error {
	for _, f := range scaffoldPlan(proj) {
		abs := filepath.Join(proj.Root, f.rel)
		if fileExists(abs) {
			rep.record(abs, actionSkipped)
			continue
		}
		content, err := render(f.tmpl, f.data)
		if err != nil {
			return fmt.Errorf("[init:scaffold] 渲染 %s: %w -> Hint: 这是 prism 自身的问题，请报告", f.rel, err)
		}
		if err := writeFile(abs, content); err != nil {
			return err
		}
		rep.record(abs, actionCreated)
	}
	return nil
}

// fileExists 判断路径是否已存在。
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// writeCommon 生成 internal/common 四个基础文件（仅首次）。
func writeCommon(proj *Project) error {
	for _, f := range scaffoldPlan(proj) {
		if !strings.HasPrefix(f.rel, "internal/common/") {
			continue
		}
		if err := writeGeneratedTemplate(filepath.Join(proj.Root, f.rel), f.tmpl, f.data); err != nil {
			return err
		}
	}
	return nil
}

// dirState 是目标目录在创建前的状态。
type dirState int

const (
	dirMissing  dirState = iota // 不存在：本次 MkdirAll 整棵新建
	dirEmpty                    // 存在但没有可见条目（只有 .git 等以 . 开头的也算空）
	dirHasFiles                 // 存在且已有内容
)

// inspectDir 探测目录状态；路径存在但不是目录时返回错误。
func inspectDir(dir string) (dirState, error) {
	info, err := os.Stat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return dirMissing, nil
	case err != nil:
		return dirMissing, fmt.Errorf("[init:dir] 无法访问目录 %s: %w -> Hint: 检查权限与路径拼写", dir, err)
	case !info.IsDir():
		return dirHasFiles, fmt.Errorf("[init:dir] %s 已存在但不是目录 -> Hint: 换一个目录名，或先移走该文件", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return dirHasFiles, fmt.Errorf("[init:dir] 无法读取目录 %s: %w -> Hint: 检查权限", dir, err)
	}
	// 以 . 开头的条目不算「已有内容」：git init 之后的 .git/.gitignore
	// 是最常见的起点，不能因此要求用户先清空目录。
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			return dirHasFiles, nil
		}
	}
	return dirEmpty, nil
}

// findProjectRoot 从 dir 向上查找最近的含 go.mod 的目录；找不到返回 ""。
func findProjectRoot(dir string) string {
	cur := dir
	for {
		if fileExists(filepath.Join(cur, "go.mod")) {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

// modulePathLike 判断参数是否像 Go 模块路径（而不是目录名）。
//
// 判据刻意保守，只拦截「几乎不可能同时是目录名」的形态：
//   - 首段是域名（至少两个点，如 github.com、example.com）；
//   - 或首段明显是域名形态（xxx.com、xxx.io、co.uk）。
//
// 像 opss、my.project 这种可以是普通目录名的写法不拦，避免误伤。
func modulePathLike(arg string) bool {
	if arg == "" || filepath.IsAbs(arg) || strings.ContainsAny(arg, "\\ ") {
		return false
	}
	arg = strings.TrimPrefix(filepath.ToSlash(filepath.Clean(arg)), "./")
	first := strings.SplitN(arg, "/", 2)[0]
	if !isDomainShaped(first) {
		return false
	}
	// 「域名 + 路径」才算模块路径；只有域名本身（如 example.com）多半是目录名。
	return strings.Contains(arg, "/")
}

// isDomainShaped 判断一段字符串是否是看起来像域名的形态。
func isDomainShaped(s string) bool {
	if strings.Count(s, ".") >= 2 {
		return true
	}
	if !strings.Contains(s, ".") || s != strings.ToLower(s) {
		return false
	}
	// 末段是常见「像 TLD」的形态才判定；避免误判 a.b 这类目录。
	return tldLike.MatchString(s)
}

// tldLike 匹配 xxx.com / xxx.io 这类域名形态。
var tldLike = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*(\.[a-z0-9-]+)*\.(com|org|net|io|cn|dev|app|go|xz|top|tech|site|ai|co|info|club|cloud|local)$`)

// validModulePath 校验 Go 模块路径的书写形态（规则与 go 工具链一致）。
func validModulePath(m string) error {
	bad := func(reason string) error {
		return fmt.Errorf("[init:module] 模块路径 %q 不合法：%s -> Hint: 用 -m 指定，如 -m example.com/opss", m, reason)
	}
	if m == "" {
		return bad("不能为空")
	}
	if strings.ContainsAny(m, " \t\r\n") {
		return bad("不能包含空白字符")
	}
	for _, r := range m {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case strings.ContainsRune("-._~/", r):
		default:
			return bad("只允许小写字母、数字与 -._~/，且不能有空格")
		}
	}
	if strings.HasPrefix(m, "-") || strings.HasPrefix(m, ".") || strings.HasPrefix(m, "/") {
		return bad("不能以 - . / 开头")
	}
	if strings.HasSuffix(m, "/") || strings.Contains(m, "//") {
		return bad("不能以 / 结尾，也不能出现 //")
	}
	for _, seg := range strings.Split(m, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return bad("路径段不能为空、. 或 ..")
		}
	}
	return nil
}

// goModTemplate 生成初始 go.mod。
//
// prism 自身不写死版本号：go 会解析最新可用版本，
// 需要固定时由用户在 go.mod 里写明。
func goModTemplate(module string) string {
	return fmt.Sprintf(`module %s

go 1.21

require (
	github.com/BurntSushi/toml v1.5.0
	google.golang.org/protobuf v1.31.0
)

// prism 依赖由 go get 解析（取最新可用版本；要固定就写死版本号）：
//   go get %s@latest
`, module, prismImportPath)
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
		fmt.Printf("    2) go mod edit -replace %s=%s\n", prismImportPath, prismModuleDir())
		fmt.Println("       go mod tidy                         首次需补依赖")
	}
	fmt.Printf("    3) 编辑 apps/%s/service/<group>/service.go   实现业务（prism gen 后生成）\n", name)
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
