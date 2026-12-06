package main

import "strings"

// goExported 把 snake_case / kebab-case 转为 PascalCase。
func goExported(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '_' || r == '-' || r == '.' })
	var b strings.Builder
	for _, part := range parts {
		if part == "" {
			continue
		}
		b.WriteString(strings.ToUpper(part[:1]))
		b.WriteString(part[1:])
	}
	return b.String()
}

// pkgNameOf 把服务名转为合法 Go 包名。
func pkgNameOf(name string) string {
	return strings.ReplaceAll(strings.ToLower(name), "-", "")
}

// protoPkg 返回协议生成包名，如 ceis -> ceispb、iot-core -> iotcorepb。
func protoPkg(name string) string { return pkgNameOf(name) + "pb" }
