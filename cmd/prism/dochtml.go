package main

import (
	"fmt"
	"html"
	"strings"
)

// 本文件实现极简 Markdown → HTML 渲染。
//
// 只支持文档里实际用到的语法：标题、段落、列表、表格、代码块、行内代码、
// 粗体、链接、引用、分隔线。刻意不引入第三方依赖——文档是只读展示，
// 复杂场景直接用 <pre> 展示原文也能接受。

// renderIndexHTML 生成导航首页。
func renderIndexHTML(mode linkMode) (string, error) {
	var b strings.Builder
	b.WriteString(docHTMLHead("prism 文档", true, mode))
	b.WriteString("<h1>prism 文档</h1>\n")
	b.WriteString("<p class=\"lead\">建议按顺序阅读：先跑通，再理解关键字，最后查具体场景。</p>\n")
	b.WriteString("<div class=\"cards\">\n")
	for i, p := range docPages() {
		fmt.Fprintf(&b, `<a class="card" href="%s">
  <span class="idx">%02d</span>
  <span class="ttl">%s</span>
  <span class="fil">%s</span>
</a>
`, docLink(p.File, mode), i+1, html.EscapeString(p.Title), html.EscapeString(p.File))
	}
	b.WriteString("</div>\n")
	b.WriteString(docHTMLFoot())
	return b.String(), nil
}

// linkMode 决定站内链接如何生成。
type linkMode int

const (
	linkHTTP  linkMode = iota // 服务模式：/doc/<file>
	linkAsset                 // 静态导出：<file>.html
)

// renderDocHTML 生成单篇文档页面。
func renderDocHTML(p docPage, markdown string, mode linkMode) string {
	var b strings.Builder
	b.WriteString(docHTMLHead(p.Title, false, mode))
	fmt.Fprintf(&b, "<article>\n%s</article>\n", markdownToHTML(markdown, mode))
	b.WriteString(docHTMLFoot())
	return b.String()
}

// docHTMLHead 输出页面头部；nav=true 时渲染侧边导航。
func docHTMLHead(title string, nav bool, mode linkMode) string {
	var b strings.Builder
	page := `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>__TITLE__ · prism</title>
<style>
:root{--fg:#1f2328;--dim:#656d76;--line:#d8dee4;--bg:#fff;--accent:#0969da;--code:#f6f8fa}
*{box-sizing:border-box}
body{margin:0;font:16px/1.7 -apple-system,BlinkMacSystemFont,"Segoe UI","Noto Sans CJK SC",sans-serif;color:var(--fg);background:var(--bg)}
.layout{display:flex;min-height:100vh}
aside{width:230px;flex:0 0 230px;border-right:1px solid var(--line);padding:22px 16px;position:sticky;top:0;height:100vh;overflow:auto}
aside .brand{font-weight:700;font-size:18px;margin-bottom:16px}
aside a{display:block;padding:6px 8px;border-radius:6px;color:var(--dim);text-decoration:none;font-size:14px}
aside a:hover{background:var(--code);color:var(--fg)}
aside a.on{background:#ddf4ff;color:var(--accent);font-weight:600}
main{flex:1;min-width:0;padding:36px 44px 80px;max-width:900px}
h1{font-size:30px;border-bottom:1px solid var(--line);padding-bottom:10px;margin:32px 0 16px}
h2{font-size:23px;border-bottom:1px solid var(--line);padding-bottom:8px;margin:34px 0 14px}
h3{font-size:18px;margin:26px 0 10px}
h4{font-size:16px;margin:20px 0 8px;color:var(--dim)}
p{margin:12px 0}
a{color:var(--accent)}
code{background:var(--code);padding:2px 6px;border-radius:5px;font-size:13.5px;font-family:ui-monospace,SFMono-Regular,Menlo,monospace}
pre{background:var(--code);padding:14px 16px;border-radius:8px;overflow:auto}
pre code{background:none;padding:0;font-size:13.5px;line-height:1.55}
table{border-collapse:collapse;margin:16px 0;width:100%;font-size:14.5px}
th,td{border:1px solid var(--line);padding:8px 12px;text-align:left;vertical-align:top}
th{background:var(--code);font-weight:600}
blockquote{margin:16px 0;padding:2px 16px;border-left:4px solid var(--line);color:var(--dim)}
hr{border:none;border-top:1px solid var(--line);margin:32px 0}
ul,ol{margin:12px 0;padding-left:26px}
li{margin:5px 0}
.lead{color:var(--dim);font-size:17px}
.cards{display:grid;grid-template-columns:repeat(auto-fill,minmax(260px,1fr));gap:14px;margin-top:26px}
.card{border:1px solid var(--line);border-radius:10px;padding:18px;text-decoration:none;color:inherit;display:flex;flex-direction:column;gap:6px}
.card:hover{border-color:var(--accent);background:#f6faff}
.card .idx{color:var(--accent);font-weight:700;font-size:13px}
.card .ttl{font-weight:600;font-size:16px}
.card .fil{color:var(--dim);font-size:13px;font-family:ui-monospace,monospace}
@media(max-width:760px){aside{display:none}main{padding:24px 18px 60px}}
</style>
</head>
<body>
<div class="layout">
`
	b.WriteString(strings.ReplaceAll(page, "__TITLE__", html.EscapeString(title)))
	b.WriteString("<aside><div class=\"brand\">prism</div>")
	b.WriteString(homeLink(mode))
	for _, p := range docPages() {
		cls := ""
		if !nav && p.File == title+".md" {
			cls = " class=\"on\""
		}
		fmt.Fprintf(&b, "<a href=\"%s\"%s>%s</a>", docLink(p.File, mode), cls, html.EscapeString(p.Title))
	}
	b.WriteString("</aside>")
	b.WriteString("<main>\n")
	return b.String()
}

// homeLink 返回首页链接。
func homeLink(mode linkMode) string {
	if mode == linkAsset {
		return "<a href=\"index.html\">首页</a>"
	}
	return "<a href=\"/\">首页</a>"
}

// docLink 返回文档页链接。
func docLink(file string, mode linkMode) string {
	if mode == linkAsset {
		return file + ".html"
	}
	return "/doc/" + file
}

// docHTMLFoot 输出页面尾部。
func docHTMLFoot() string {
	return "</main>\n</div>\n</body>\n</html>\n"
}

// markdownToHTML 把 Markdown 转成 HTML 片段。
func markdownToHTML(md string, mode linkMode) string {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	var b strings.Builder

	inCode := false
	var codeLang string
	var codeLines []string

	inTable := false
	var tableRows [][]string

	flushTable := func() {
		if !inTable {
			return
		}
		b.WriteString("<table>\n")
		for i, row := range tableRows {
			tag := "td"
			if i == 0 {
				tag = "th"
			}
			b.WriteString("<tr>")
			for _, cell := range row {
				fmt.Fprintf(&b, "<%s>%s</%s>", tag, inlineHTML(cell, mode), tag)
			}
			b.WriteString("</tr>\n")
		}
		b.WriteString("</table>\n")
		inTable = false
		tableRows = nil
	}

	inList, listOrdered := false, false
	closeList := func() {
		if !inList {
			return
		}
		if listOrdered {
			b.WriteString("</ol>\n")
		} else {
			b.WriteString("</ul>\n")
		}
		inList = false
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		// 代码块
		if strings.HasPrefix(trimmed, "```") {
			if inCode {
				fmt.Fprintf(&b, "<pre><code class=\"lang-%s\">%s</code></pre>\n",
					html.EscapeString(codeLang), html.EscapeString(strings.Join(codeLines, "\n")))
				inCode, codeLang, codeLines = false, "", nil
				continue
			}
			flushTable()
			closeList()
			inCode = true
			codeLang = strings.TrimPrefix(trimmed, "```")
			continue
		}
		if inCode {
			codeLines = append(codeLines, line)
			continue
		}

		// 表格行
		if strings.HasPrefix(trimmed, "|") && strings.HasSuffix(trimmed, "|") {
			cells := splitTableRow(trimmed)
			if isTableSeparator(cells) {
				continue
			}
			closeList()
			inTable = true
			tableRows = append(tableRows, cells)
			continue
		}
		flushTable()

		if trimmed == "" {
			closeList()
			continue
		}

		// 标题
		if level, text := headingOf(trimmed); level > 0 {
			closeList()
			fmt.Fprintf(&b, "<h%d>%s</h%d>\n", level, inlineHTML(text, mode), level)
			continue
		}

		// 分隔线
		if trimmed == "---" || trimmed == "***" {
			closeList()
			b.WriteString("<hr>\n")
			continue
		}

		// 引用
		if strings.HasPrefix(trimmed, ">") {
			closeList()
			fmt.Fprintf(&b, "<blockquote>%s</blockquote>\n", inlineHTML(strings.TrimSpace(strings.TrimPrefix(trimmed, ">")), mode))
			continue
		}

		// 无序列表
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
			if !inList || listOrdered {
				closeList()
				b.WriteString("<ul>\n")
				inList, listOrdered = true, false
			}
			fmt.Fprintf(&b, "<li>%s</li>\n", inlineHTML(strings.TrimSpace(trimmed[2:]), mode))
			continue
		}
		// 有序列表
		if n, text := orderedItemOf(trimmed); n > 0 {
			if !inList || !listOrdered {
				closeList()
				b.WriteString("<ol>\n")
				inList, listOrdered = true, true
			}
			fmt.Fprintf(&b, "<li>%s</li>\n", inlineHTML(text, mode))
			continue
		}

		closeList()
		fmt.Fprintf(&b, "<p>%s</p>\n", inlineHTML(trimmed, mode))
	}

	flushTable()
	closeList()
	if inCode {
		fmt.Fprintf(&b, "<pre><code>%s</code></pre>\n", html.EscapeString(strings.Join(codeLines, "\n")))
	}
	return b.String()
}

// headingOf 解析 "# Title" 形式；返回层级与文本。
func headingOf(line string) (int, string) {
	level := 0
	for level < len(line) && line[level] == '#' {
		level++
	}
	if level == 0 || level > 6 || level >= len(line) || line[level] != ' ' {
		return 0, ""
	}
	return level, strings.TrimSpace(line[level+1:])
}

// orderedItemOf 解析 "1. text" 形式。
func orderedItemOf(line string) (int, string) {
	i := 0
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	if i == 0 || i+1 >= len(line) || line[i] != '.' || line[i+1] != ' ' {
		return 0, ""
	}
	return 1, strings.TrimSpace(line[i+2:])
}

// splitTableRow 按未转义的 | 切分表格行。
func splitTableRow(line string) []string {
	inner := strings.TrimSuffix(strings.TrimPrefix(line, "|"), "|")
	parts := strings.Split(inner, "|")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		// 还原 \| 转义（表格里写 markdown 管道符的情形）
		out = append(out, strings.ReplaceAll(strings.TrimSpace(p), `\|`, "|"))
	}
	return out
}

// isTableSeparator 判断是否是 |---|---| 分隔行。
func isTableSeparator(cells []string) bool {
	for _, c := range cells {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if strings.Trim(c, ":-") != "" {
			return false
		}
	}
	return true
}

// inlineHTML 转义并处理行内语法：代码、粗体、链接。
func inlineHTML(s string, mode linkMode) string {
	// 先抽出行内代码，避免其中的字符被当作语法
	type span struct{ ph, text string }
	var spans []span

	var out strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '`' {
			end := strings.IndexByte(s[i+1:], '`')
			if end >= 0 {
				code := s[i+1 : i+1+end]
				ph := fmt.Sprintf("\x00%d\x00", len(spans))
				spans = append(spans, span{ph, "<code>" + html.EscapeString(code) + "</code>"})
				out.WriteString(ph)
				i += end + 2
				continue
			}
		}
		out.WriteByte(s[i])
		i++
	}

	text := html.EscapeString(out.String())

	// 链接 [text](url)
	text = replaceLinks(text, mode)
	// 粗体 **x**
	text = replaceBold(text)

	for _, sp := range spans {
		text = strings.ReplaceAll(text, sp.ph, sp.text)
	}
	// 行内代码占位符里的 \x00 会被 html.EscapeString 保留，这里无需处理
	return text
}

// replaceLinks 把 [text](url) 转成 <a>。输入已转义。
func replaceLinks(s string, mode linkMode) string {
	var b strings.Builder
	for {
		open := strings.Index(s, "[")
		if open < 0 {
			b.WriteString(s)
			break
		}
		mid := strings.Index(s[open:], "](")
		if mid < 0 {
			b.WriteString(s)
			break
		}
		mid += open
		close := strings.IndexByte(s[mid+2:], ')')
		if close < 0 {
			b.WriteString(s)
			break
		}
		close += mid + 2
		b.WriteString(s[:open])
		label := s[open+1 : mid]
		href := s[mid+2 : close]
		// 站内 .md 链接：服务模式指向 /doc/ 路由，导出模式指向同名 .html
		if strings.HasSuffix(href, ".md") && !strings.Contains(href, "://") {
			if mode == linkAsset {
				href = href + ".html"
			} else if !strings.Contains(href, "/") {
				href = "/doc/" + href
			}
		}
		fmt.Fprintf(&b, `<a href="%s">%s</a>`, href, label)
		s = s[close+1:]
	}
	return b.String()
}

// replaceBold 把 **x** 转成 <strong>。
func replaceBold(s string) string {
	for {
		start := strings.Index(s, "**")
		if start < 0 {
			return s
		}
		end := strings.Index(s[start+2:], "**")
		if end < 0 {
			return s
		}
		end += start + 2
		s = s[:start] + "<strong>" + s[start+2:end] + "</strong>" + s[end+2:]
	}
}
