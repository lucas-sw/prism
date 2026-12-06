package main

import (
	"bytes"
	"embed"
	"text/template"
)

//go:embed templates/*.tmpl
var tmplFS embed.FS

// tmpl 是所有模板的集合：run.go 复用其中的 service 子模板。
var tmpl = template.Must(template.ParseFS(tmplFS, "templates/*.tmpl"))

// render 执行指定模板。
func render(name string, data any) ([]byte, error) {
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
