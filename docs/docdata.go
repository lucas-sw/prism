// Package docs 把本目录下的 Markdown 文档嵌入二进制。
//
// go:embed 只能引用包目录及其子目录，因此把嵌入声明放在这里，
// 由 cmd/prism 通过 docs.FS 读取。
package docs

import "embed"

// FS 是嵌入的文档集合，路径前缀为 "docs/"。
//
//go:embed *.md *.svg
var FS embed.FS
