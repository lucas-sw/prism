package main

import (
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/lucas-sw/prism/docs"
)

// 文档由 github.com/lucas-sw/prism/docs 包嵌入二进制：
// prism doc web 不依赖源码目录，内网离线可用。
var docsFS = docs.FS

// defaultDocAddr 是 prism doc web 的默认监听地址。
const defaultDocAddr = "127.0.0.1:8099"

// docUsage 是 prism doc 的用法说明。
const docUsage = `用法:
  prism doc web [-addr host:port]   启动内置文档服务（默认 127.0.0.1:8099）
  prism doc export <目录>            导出为静态站点，可放到任意静态服务器
  prism doc -h                      显示本帮助

说明:
  文档已嵌入 prism 二进制，无需源码目录、无需网络。
  默认监听 127.0.0.1 只对本机可见；需要团队共享时用 -addr 0.0.0.0:8099。
`

// docPage 是导航栏的一项。
type docPage struct {
	File  string // 文件名，如 USAGE.md
	Title string // 显示标题
}

// cmdDoc 实现 `prism doc` 子命令。
func cmdDoc(args []string) int {
	if len(args) == 0 {
		// 裸 `prism doc` 直接启动服务，与 `prism doc web` 等价。
		return cmdDocWeb(nil)
	}
	switch args[0] {
	case "web":
		return cmdDocWeb(args[1:])
	case "export":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "[doc:export] 缺少目标目录 -> Hint: prism doc export ./docs-site")
			return 2
		}
		return cmdDocExport(args[1])
	case "-h", "--help", "help":
		fmt.Print(docUsage)
		return 0
	}
	fmt.Print(docUsage)
	return 2
}

// cmdDocWeb 启动内置文档服务。
func cmdDocWeb(args []string) int {
	addr := defaultDocAddr
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-h", "--help", "help":
			fmt.Print(docUsage)
			return 0
		case "-addr", "--addr":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "-addr 需要一个地址参数")
				return 2
			}
			addr = args[i+1]
			i++
		default:
			fmt.Fprintf(os.Stderr, "%s\n", docUsage)
			return 2
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", serveDocIndex)
	mux.HandleFunc("/doc/", serveDocPage)
	mux.HandleFunc("/raw/", serveDocRaw)

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[doc:listen] %s 无法监听: %v -> Hint: 用 -addr 换一个端口\n", addr, err)
		return 1
	}

	fmt.Printf("prism 文档服务已启动\n\n")
	fmt.Printf("  打开   http://%s\n", ln.Addr())
	fmt.Printf("  停止   Ctrl+C\n\n")

	srv := &http.Server{Handler: mux}
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		fmt.Fprintf(os.Stderr, "[doc:serve] %v\n", err)
		return 1
	}
	return 0
}

// cmdDocExport 把文档导出为静态站点目录。
func cmdDocExport(dir string) int {
	if dir == "" {
		fmt.Fprintln(os.Stderr, "[doc:export] 缺少目标目录 -> Hint: prism doc export ./docs-site")
		return 2
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "[doc:export] 创建目录失败: %v\n", err)
		return 1
	}

	pages := docPages()
	// 首页
	index, err := renderIndexHTML(linkAsset)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[doc:export] %v\n", err)
		return 1
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(index), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "[doc:export] 写入 index.html 失败: %v\n", err)
		return 1
	}

	for _, p := range pages {
		md, err := docsFS.ReadFile(p.File)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[doc:export] 读取 %s 失败: %v\n", p.File, err)
			return 1
		}
		html := renderDocHTML(p, string(md), linkAsset)
		if err := os.WriteFile(filepath.Join(dir, p.File+".html"), []byte(html), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "[doc:export] 写入 %s 失败: %v\n", p.File, err)
			return 1
		}
	}

	fmt.Printf("✓ 已导出 %d 篇文档到 %s\n", len(pages)+1, dir)
	fmt.Printf("  打开 %s\n", filepath.Join(dir, "index.html"))
	return 0
}

// docPages 按固定顺序返回全部文档。
//
// 顺序即导航顺序：先上手，再概念，最后参考。
func docPages() []docPage {
	return []docPage{
		{"GUIDE.md", "用户指南（先看这个）"},
		{"TOML.md", "TOML 关键字"},
		{"TEMPLATES.md", "示范模板"},
		{"USAGE.md", "使用手册（主文档）"},
		{"INSTALL.md", "安装"},
		{"CLI.md", "命令参考"},
		{"PARADIGM.md", "工程范式"},
		{"LAYOUT.md", "目录结构"},
		{"ARCHITECTURE.md", "架构"},
		{"PATTERNS.md", "实战模式"},
		{"RELEASE.md", "发布流程"},
		{"VERIFY.md", "验收流程"},
	}
}

// serveDocIndex 输出导航首页。
func serveDocIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	body, err := renderIndexHTML(linkHTTP)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeHTML(w, body)
}

// serveDocPage 输出单篇文档。
func serveDocPage(w http.ResponseWriter, r *http.Request) {
	name := path.Base(r.URL.Path)
	md, err := docsFS.ReadFile(name)
	if err != nil {
		http.Error(w, "文档不存在: "+name, http.StatusNotFound)
		return
	}
	writeHTML(w, renderDocHTML(docPage{File: name, Title: titleOf(name)}, string(md), linkHTTP))
}

// serveDocRaw 输出 Markdown 原文，便于 curl 或复制。
func serveDocRaw(w http.ResponseWriter, r *http.Request) {
	name := path.Base(r.URL.Path)
	md, err := docsFS.ReadFile(name)
	if err != nil {
		http.Error(w, "文档不存在: "+name, http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", rawContentType(name))
	_, _ = w.Write(md)
}

// rawContentType 按扩展名给出 Content-Type；
// 收窄到实际嵌入的两类，避免回显任意类型。
func rawContentType(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".svg":
		return "image/svg+xml"
	case ".md":
		return "text/markdown; charset=utf-8"
	}
	return "application/octet-stream"
}

// writeHTML 统一设置响应头并写出。
func writeHTML(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(body))
}

// titleOf 返回文档标题（取首个一级标题，缺省用文件名）。
func titleOf(name string) string {
	for _, p := range docPages() {
		if p.File == name {
			return p.Title
		}
	}
	return strings.TrimSuffix(name, ".md")
}

// docIndexFiles 返回 docs 目录下的全部 markdown 文件名（排序）。
func docIndexFiles() []string {
	entries, err := fs.ReadDir(docsFS, ".")
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".md") {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}
