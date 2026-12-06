package main

import (
	"testing"
)

func TestChecksCoverCoreTools(t *testing.T) {
	cs := checks()
	want := map[string]bool{
		"go": false, "protoc": false, "protoc-gen-go": false, "protoc-gen-prism": false,
	}
	for _, c := range cs {
		if _, ok := want[c.name]; ok {
			want[c.name] = true
		}
		if c.required && c.hint == "" {
			t.Fatalf("%s: 必需项缺少 hint", c.name)
		}
	}
	for name, found := range want {
		if !found {
			t.Fatalf("缺少检查项 %s", name)
		}
	}
}

func TestFixCommandsAreWellFormed(t *testing.T) {
	for _, c := range checks() {
		if len(c.fix) == 0 {
			continue
		}
		if c.fix[0] != "go" || c.fix[1] != "install" {
			t.Fatalf("%s: 意外的修复命令 %v", c.name, c.fix)
		}
	}
}

func TestRunDoctorReportsMissing(t *testing.T) {
	// 当前环境缺失项返回非零；齐全时返回零。两种都合法，只保证不 panic。
	code := runDoctor(false)
	if code != 0 && code != 1 {
		t.Fatalf("unexpected exit code %d", code)
	}
}
