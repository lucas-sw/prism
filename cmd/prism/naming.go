package main

import (
	"os"
	"regexp"
	"strings"
)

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
	s := strings.ToLower(name)
	s = strings.ReplaceAll(s, "-", "")
	return strings.ReplaceAll(s, "_", "")
}

// protoPkg 返回协议生成包名，如 ceis -> ceispb、iot-core -> iotcorepb。
func protoPkg(name string) string { return pkgNameOf(name) + "pb" }

// goPackageDecl 匹配 proto 里的 option go_package = "...;<pkg>"。
var goPackageDecl = regexp.MustCompile(`(?m)^\s*option\s+go_package\s*=\s*"([^"]*)"`)

// goPkgNameOfProto 读取 .proto 里 go_package 声明的包名。
//
// protoc-gen-go 生成的 .pb.go 用的是 go_package 里 `;` 后的名字，
// 因此胶水代码必须用同一个名字；缺失或未写 `;包名` 时返回空串，
// 由调用方回落到按协议名推导的 protoPkg。
func goPkgNameOfProto(protoFile string) string {
	data, err := os.ReadFile(protoFile)
	if err != nil {
		return ""
	}
	m := goPackageDecl.FindSubmatch(data)
	if m == nil {
		return ""
	}
	_, name, ok := strings.Cut(string(m[1]), ";")
	if !ok {
		return ""
	}
	return strings.TrimSpace(name)
}

// protoPkgOfProto 返回协议使用的 Go 包名：优先 go_package 声明，其次按名字推导。
func protoPkgOfProto(protoFile, name string) string {
	if pkg := goPkgNameOfProto(protoFile); pkg != "" {
		return pkg
	}
	return protoPkg(name)
}
