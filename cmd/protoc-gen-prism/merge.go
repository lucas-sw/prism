package main

import (
	"regexp"
	"sort"
	"strings"
)

// mergeRoleFiles 把某个角色的多个生成文件合并成单个 prism.pb.go。
//
// 用途：目录即服务架构下每个协议只需一个 api 包，对外只暴露一份 DO NOT EDIT 文件。
func mergeRoleFiles(files map[string]string, pkg, role, selfPath, msgPkg string) string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)

	imports := map[string]bool{}
	var bodies []string
	for _, name := range names {
		imp, body := splitImportBlock(files[name])
		for _, line := range imp {
			// 合并后消息类型与本文件同包，去掉自引用 import
			if selfPath != "" && strings.Contains(line, "\""+selfPath+"\"") {
				continue
			}
			if line != "" {
				imports[line] = true
			}
		}
		// 同包内不再需要包名前缀
		if msgPkg != "" {
			body = strings.ReplaceAll(body, msgPkg+".", "")
		}
		body = renameService(body, role)
		if b := strings.TrimSpace(body); b != "" {
			bodies = append(bodies, b)
		}
	}

	imports = filterUsedImports(imports, strings.Join(bodies, "\n"))

	var b strings.Builder
	b.WriteString(Marker)
	b.WriteString("\n\npackage ")
	b.WriteString(pkg)
	b.WriteString("\n\n")

	if len(imports) > 0 {
		b.WriteString("import (\n")
		for _, line := range sortedImports(imports) {
			b.WriteString(line)
			b.WriteString("\n")
		}
		b.WriteString(")\n\n")
	}
	for _, body := range bodies {
		b.WriteString(body)
		b.WriteString("\n\n")
	}
	return b.String()
}

// filterUsedImports 只保留在正文中真正被引用的 import，避免合并后出现未使用导入。
func filterUsedImports(imports map[string]bool, body string) map[string]bool {
	out := make(map[string]bool, len(imports))
	for line := range imports {
		qual := importQualifier(line)
		if qual == "" {
			continue
		}
		if strings.Contains(body, qual+".") {
			out[line] = true
		}
	}
	return out
}

// importQualifier 返回 import 行在代码中使用的包名。
func importQualifier(line string) string {
	trimmed := strings.TrimSpace(line)
	if i := strings.Index(trimmed, "\""); i > 0 {
		return strings.TrimSpace(trimmed[:i]) // 显式别名
	}
	path := strings.Trim(trimmed, "\"")
	if path == "" {
		return ""
	}
	parts := strings.Split(path, "/")
	return parts[len(parts)-1]
}

// splitImportBlock 拆出 import 块内的行与剩余正文。
func splitImportBlock(content string) (imports []string, body string) {
	idx := strings.Index(content, "import (")
	if idx < 0 {
		// 没有 import 块：跳过 header 的 package 行
		if p := strings.Index(content, "package "); p >= 0 {
			if nl := strings.Index(content[p:], "\n"); nl >= 0 {
				return nil, content[p+nl+1:]
			}
		}
		return nil, content
	}
	rest := content[idx+len("import ("):]
	end := strings.Index(rest, "\n)")
	if end < 0 {
		return nil, content
	}
	for _, line := range strings.Split(rest[:end], "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			imports = append(imports, "\t"+line)
		}
	}
	return imports, rest[end+2:]
}

// sortedImports 让标准库排在前面，组内按字典序，保证生成结果稳定。
func sortedImports(set map[string]bool) []string {
	var std, other []string
	for line := range set {
		trimmed := strings.TrimSpace(line)
		// 别名导入形如 `client "path"`
		path := trimmed
		if i := strings.Index(trimmed, "\""); i >= 0 {
			path = trimmed[i:]
		}
		if strings.HasPrefix(path, "\"") && !strings.Contains(path, ".") {
			std = append(std, line)
			continue
		}
		other = append(other, line)
	}
	sort.Strings(std)
	sort.Strings(other)
	out := append([]string{}, std...)
	if len(std) > 0 && len(other) > 0 {
		out = append(out, "")
	}
	return append(out, other...)
}

var (
	reNewService = regexp.MustCompile(`\bNewService\b`)
	reService    = regexp.MustCompile(`\bService\b`)
)

// renameService 按角色把 Service 改名为 ServerService / ClientService。
func renameService(body, role string) string {
	svc := "ClientService"
	if role == "server" {
		svc = "ServerService"
	}
	body = reNewService.ReplaceAllString(body, "New"+svc)
	return reService.ReplaceAllString(body, svc)
}
