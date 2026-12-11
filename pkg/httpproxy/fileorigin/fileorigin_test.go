package fileorigin

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/lucas-sw/prism/pkg/httpproxy/contract"
)

func TestFileFetch(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("abc"), 100)
	if err := os.WriteFile(filepath.Join(dir, "fw.bin"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := New(Config{Root: dir})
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
	obj2, err := f.Open(context.Background(), "fw.bin", 100)
	if err != nil || obj2.Start != 100 {
		t.Fatalf("resume: obj=%+v err=%v", obj2, err)
	}
	rest, _ := io.ReadAll(obj2.Body)
	obj2.Body.Close()
	if !bytes.Equal(rest, data[100:]) {
		t.Fatal("续传内容不一致")
	}
	if _, err := f.Open(context.Background(), "nope.bin", 0); !errors.Is(err, contract.ErrNotFound) {
		t.Fatalf("want not found, got %v", err)
	}
}
