package main

import (
	"fmt"
	"html"
	"strings"
)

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
