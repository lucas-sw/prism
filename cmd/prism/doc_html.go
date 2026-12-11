package main

import (
	"fmt"
	"html"
	"strings"
)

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
