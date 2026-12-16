package worker

import (
	"io"
	"os"
	"testing"

	"github.com/lucas-sw/prism/pkg/httpproxy/internal/store"
)

// TestReuseArchive 验证重启后既能复用新归档，也能读取旧的 objects/*.bin。
func TestReuseArchive(t *testing.T) {
	dir := t.TempDir()
	d, err := store.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	const key = "a/ota/file.tar.zst"
	legacy := d.ObjectPath(key, ".bin")
	part, err := d.OpenPart(key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.File.WriteString("data"); err != nil {
		t.Fatal(err)
	}
	if err := part.File.Close(); err != nil {
		t.Fatal(err)
	}
	if err := d.Commit(key, 4, "etag"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{d.ObjectPath(key, ".bin"), legacy} {
		if path == legacy {
			if err := os.Rename(d.ObjectPath(key, ".tar.zst"), legacy); err != nil {
				t.Fatal(err)
			}
		}
		reopened, err := store.New(dir)
		if err != nil {
			t.Fatal(err)
		}
		w := Worker{Key: key, Store: reopened}
		f, size, tag, ok := w.reuse()
		if !ok || size != 4 || tag != "etag" || f.Name() != path {
			t.Fatalf("reuse %s size=%d tag=%q ok=%v", path, size, tag, ok)
		}
		b, err := io.ReadAll(f)
		f.Close()
		if err != nil || string(b) != "data" {
			t.Fatalf("data=%q err=%v", b, err)
		}
	}
}
