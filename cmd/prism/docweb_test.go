package main

import (
	"strings"
	"testing"
)

// TestMarkdownHeading 验证标题解析。
func TestMarkdownHeading(t *testing.T) {
	cases := []struct {
		line  string
		level int
		text  string
	}{
		{"# 一级", 1, "一级"},
		{"### 三级标题", 3, "三级标题"},
		{"#无空格", 0, ""},
		{"####### 七级", 0, ""},
		{"普通文本", 0, ""},
	}
	for _, c := range cases {
		lv, tx := headingOf(c.line)
		if lv != c.level || tx != c.text {
			t.Fatalf("headingOf(%q) = (%d,%q)，期望 (%d,%q)", c.line, lv, tx, c.level, c.text)
		}
	}
}

// TestMarkdownRendering 验证主要语法都能渲染成 HTML。
func TestMarkdownRendering(t *testing.T) {
	md := "# 标题\n\n正文 **粗体** 与 `代码`。\n\n" +
		"- 条目一\n- 条目二\n\n" +
		"1. 有序一\n2. 有序二\n\n" +
		"| 列A | 列B |\n| --- | --- |\n| 1 | 2 |\n\n" +
		"```go\nfmt.Println(\"x\")\n```\n\n" +
		"> 引用内容\n\n---\n"
	html := markdownToHTML(md, linkHTTP)

	for _, want := range []string{
		"<h1>标题</h1>", "<strong>粗体</strong>", "<code>代码</code>",
		"<ul>", "<li>条目一</li>", "<ol>", "<li>有序一</li>",
		"<table>", "<th>列A</th>", "<td>1</td>",
		"<pre><code class=\"lang-go\">", "fmt.Println",
		"<blockquote>引用内容</blockquote>", "<hr>",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("渲染结果缺少 %q\n---\n%s", want, html)
		}
	}
}

// TestMarkdownEscape 验证 HTML 特殊字符被转义，避免注入。
func TestMarkdownEscape(t *testing.T) {
	html := markdownToHTML("危险内容 <script>alert(1)</script>", linkHTTP)
	if strings.Contains(html, "<script>") {
		t.Fatalf("应转义 script 标签，得到: %s", html)
	}
	if !strings.Contains(html, "&lt;script&gt;") {
		t.Fatalf("应输出转义后的内容，得到: %s", html)
	}
}

// TestInlineCodeProtection 验证行内代码中的 markdown 语法不被解析。
func TestInlineCodeProtection(t *testing.T) {
	html := markdownToHTML("使用 `**不是粗体**` 写法", linkHTTP)
	if strings.Contains(html, "<strong>") {
		t.Fatalf("行内代码里的 ** 不应变成粗体: %s", html)
	}
	if !strings.Contains(html, "<code>**不是粗体**</code>") {
		t.Fatalf("应保留为行内代码: %s", html)
	}
}

// TestLinkModes 验证服务模式与导出模式的链接生成差异。
func TestLinkModes(t *testing.T) {
	md := "见 [CLI](CLI.md) 与 [外站](https://example.com)。"

	httpHTML := markdownToHTML(md, linkHTTP)
	if !strings.Contains(httpHTML, `href="/doc/CLI.md"`) {
		t.Fatalf("服务模式应指向 /doc/，得到: %s", httpHTML)
	}

	assetHTML := markdownToHTML(md, linkAsset)
	if !strings.Contains(assetHTML, `href="CLI.md.html"`) {
		t.Fatalf("导出模式应指向 .html，得到: %s", assetHTML)
	}
	if !strings.Contains(assetHTML, `href="https://example.com"`) {
		t.Fatalf("外链应保持不变: %s", assetHTML)
	}
}

// TestDocPagesEmbedded 验证全部登记的文档都已嵌入二进制。
func TestDocPagesEmbedded(t *testing.T) {
	pages := docPages()
	if len(pages) == 0 {
		t.Fatal("文档列表为空")
	}
	for _, p := range pages {
		data, err := docsFS.ReadFile(p.File)
		if err != nil {
			t.Fatalf("文档 %s 未嵌入: %v", p.File, err)
		}
		if len(data) == 0 {
			t.Fatalf("文档 %s 为空", p.File)
		}
	}
}

// TestRenderIndex 验证首页包含全部文档入口。
func TestRenderIndex(t *testing.T) {
	html, err := renderIndexHTML(linkHTTP)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range docPages() {
		if !strings.Contains(html, "/doc/"+p.File) {
			t.Fatalf("首页缺少入口 %s", p.File)
		}
	}
}

// TestRawContentType 验证原始文件按扩展名给出正确的 Content-Type。
func TestRawContentType(t *testing.T) {
	cases := map[string]string{
		"architecture.svg": "image/svg+xml",
		"USAGE.md":         "text/markdown; charset=utf-8",
		"unknown.bin":      "application/octet-stream",
	}
	for name, want := range cases {
		if got := rawContentType(name); got != want {
			t.Errorf("%s: 期望 %q，得到 %q", name, want, got)
		}
	}
}

// TestArchitectureSVGEmbedded 验证架构图已随二进制嵌入。
func TestArchitectureSVGEmbedded(t *testing.T) {
	data, err := docsFS.ReadFile("architecture.svg")
	if err != nil {
		t.Fatalf("architecture.svg 未嵌入: %v", err)
	}
	if !strings.HasPrefix(string(data), "<?xml") || !strings.Contains(string(data), "<svg") {
		t.Fatal("architecture.svg 内容不像是合法的 SVG")
	}
}
