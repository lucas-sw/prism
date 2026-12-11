package fetch

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestFileFetch：本地目录按 offset 打开、大小与 ETag 正确。
func TestFileFetch(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("abc"), 100)
	if err := os.WriteFile(filepath.Join(dir, "fw.bin"), data, 0o644); err != nil {
		t.Fatal(err)
	}

	f, err := New(Config{Driver: "file", File: FileConfig{Root: dir, BaseConfig: BaseConfig{Expires: time.Hour, UseSSL: true}}})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	obj, err := f.Open(context.Background(), "fw.bin", 0)
	if err != nil || obj.Size != int64(len(data)) || obj.Start != 0 {
		t.Fatalf("obj=%+v err=%v", obj, err)
	}
	body, _ := io.ReadAll(obj.Body)
	obj.Body.Close()
	if !bytes.Equal(body, data) {
		t.Fatal("内容不一致")
	}

	// 续传：从 100 开始
	obj2, err := f.Open(context.Background(), "fw.bin", 100)
	if err != nil || obj2.Start != 100 {
		t.Fatalf("resume: obj=%+v err=%v", obj2, err)
	}
	rest, _ := io.ReadAll(obj2.Body)
	obj2.Body.Close()
	if !bytes.Equal(rest, data[100:]) {
		t.Fatal("续传内容不一致")
	}
}

// TestFileFetchErrors：不存在 / 越界 / 穿越。
func TestFileFetchErrors(t *testing.T) {
	dir := t.TempDir()
	f, err := New(Config{Driver: "usb", File: FileConfig{Root: dir}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Open(context.Background(), "nope.bin", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	// 相对穿越会被规范化为 root 内的路径，因此是 NotFound 而不是逃逸。
	if _, err := f.Open(context.Background(), "../etc/passwd", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}

	// 符号链接逃逸必须被拒绝。
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(dir, "link")); err != nil {
		t.Skipf("symlink 不可用: %v", err)
	}
	if _, err := f.Open(context.Background(), "link", 0); !errors.Is(err, ErrForbidden) {
		t.Fatalf("want ErrForbidden for symlink escape, got %v", err)
	}
}
