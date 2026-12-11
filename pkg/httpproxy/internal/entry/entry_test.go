package entry

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestFailVisibleToAll：Failed 后所有读者拿到同一错误。
func TestFailVisibleToAll(t *testing.T) {
	e := New("k")
	go func() {
		time.Sleep(10 * time.Millisecond)
		e.Fail(errors.New("boom"))
	}()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := e.Wait(ctx); err == nil {
		t.Fatal("应返回错误")
	}

	r := e.Reader(0, -1)
	if _, err := r.Read(make([]byte, 8)); err == nil {
		t.Fatal("读者也应拿到错误")
	}
}

// TestDoneAllowsRead：完成后读者可读到全部字节并 EOF。
func TestDoneAllowsRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.bin")
	if err := os.WriteFile(path, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	e := New("k")
	e.SetSize(5, `"v1"`)
	e.SetFile(f, 5)
	e.Done(f, 5)

	b, err := io.ReadAll(e.Reader(0, 4))
	if err != nil || string(b) != "hello" {
		t.Fatalf("读=%q err=%v", b, err)
	}
}
