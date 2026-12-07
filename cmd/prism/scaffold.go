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
	// 根目录不再放 main.go：入口落在各 app 的 apps/<app>/main.go，
	// 由 gen 在知道 app 列表后补齐（见 ensureScaffold）。
	files := []scaffoldFile{}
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
	// Go 模块路径不限制大小写（如 …/DCPC/opss 合法），这里只拦截
	// 空白、非 ASCII 与路径分隔符以外的字符。
	for _, r := range m {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("-._~/", r):
		default:
			return bad("只允许字母、数字与 -._~ /，且不能有空格或非 ASCII 字符")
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

// prismSourceDir 返回可用的本机 prism 源码目录（含 go.mod）；定位不到时返回空串。
// 用于在「下一步」里提示 prism proxy 的取值。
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

// prismModuleDir 返回本 CLI 所在的 prism 源码目录。
// 通过 go install 安装时无法得知源码位置，此时给出占位说明。
func prismModuleDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "<path-to-prism>"
	}
	dir := filepath.Dir(exe)
	if filepath.Base(dir) == ".bin" {
		if repo, err := filepath.Abs(filepath.Dir(dir)); err == nil {
			return repo
		}
	}
	return "<path-to-prism>"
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
