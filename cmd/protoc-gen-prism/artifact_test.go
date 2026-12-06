package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGeneratedPolicy(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "z_protocol.pb.go")
	content := []byte(Marker + "\npackage x\n")

	changed, err := WriteGenerated(path, content)
	if err != nil || !changed {
		t.Fatalf("first write: changed=%v err=%v", changed, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o444 {
		t.Fatalf("perm = %o, want 0444", got)
	}

	// 二次写入相同内容：零 diff
	changed, err = WriteGenerated(path, content)
	if err != nil || changed {
		t.Fatalf("second write: changed=%v err=%v, want changed=false", changed, err)
	}
}

func TestGeneratedRefusesHandWritten(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "z_protocol.pb.go")
	if err := os.WriteFile(path, []byte("package x // hand written\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteGenerated(path, []byte(Marker+"\npackage x\n")); err == nil {
		t.Fatal("expected refusal to overwrite hand-written file")
	}
}

func TestSkeletonNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cmd_0x00.go")

	created, err := WriteSkeleton(path, []byte("package h\n\n// v1\n"))
	if err != nil || !created {
		t.Fatalf("first: created=%v err=%v", created, err)
	}
	info, _ := os.Stat(path)
	if got := info.Mode().Perm(); got != 0o644 {
		t.Fatalf("perm = %o, want 0644", got)
	}

	created, err = WriteSkeleton(path, []byte("package h\n\n// v2 changed\n"))
	if err != nil || created {
		t.Fatalf("second: created=%v err=%v, want created=false", created, err)
	}
	body, _ := os.ReadFile(path)
	if string(body) != "package h\n\n// v1\n" {
		t.Fatalf("skeleton was overwritten: %q", body)
	}
}

// 生成物是只读的；内容变化时必须能覆盖，否则第二次生成会失败。
func TestWriteGeneratedOverwritesReadOnly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "z_x.pb.go")

	first := []byte("// " + Marker + "\npackage x\n")
	if changed, err := WriteGenerated(path, first); err != nil || !changed {
		t.Fatalf("首次写入失败: changed=%v err=%v", changed, err)
	}

	second := []byte("// " + Marker + "\npackage x\n// 内容已变\n")
	changed, err := WriteGenerated(path, second)
	if err != nil {
		t.Fatalf("只读文件覆盖失败: %v", err)
	}
	if !changed {
		t.Fatal("内容变化应报告 changed")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "内容已变") {
		t.Fatalf("内容未更新: %q", got)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o444 {
		t.Fatalf("生成物应恢复只读，实际 %v", info.Mode().Perm())
	}
}
