package main

import (
	"strings"
	"testing"
)

// 生成的 Makefile 必须指向 proto/<name>.toml，而不是已废弃的 configs/。
func TestGenMakefileUsesProtoConfig(t *testing.T) {
	got := renderMakefile("server", "example.com/x", "ceis")
	for _, want := range []string{"PROTO   := ceis", "proto/$(PROTO).toml", "-module=$(MODULE)", "bin: gen", "run: bin"} {
		if !strings.Contains(got, want) {
			t.Fatalf("Makefile 缺少 %q", want)
		}
	}
	for _, bad := range []string{"configs/", "go run .", "ceis.desc"} {
		if strings.Contains(got, bad) {
			t.Fatalf("Makefile 仍含 %q", bad)
		}
	}
}
