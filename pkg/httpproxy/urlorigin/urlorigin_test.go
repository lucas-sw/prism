package urlorigin

import (
	"context"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestDownloadCADir 验证临时信任只作用于本次 HTTPS 下载，增删或修复 PEM 后立即生效。
func TestDownloadCADir(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "pkg.tar.zst", time.Time{}, strings.NewReader("firmware"))
	}))
	defer srv.Close()
	dir := filepath.Join(t.TempDir(), "ssl")
	f, err := New(Config{Template: srv.URL + "/{key}", CADir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ctx := context.Background()
	if obj, err := f.Open(ctx, "pkg.tar.zst", 0); err == nil {
		obj.Body.Close()
		t.Fatal("trusted a private certificate without its CA directory")
	}

	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(filepath.Join(dir, "ignored.crt"), ca, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "nested.pem"), 0700); err != nil {
		t.Fatal(err)
	}
	if obj, err := f.Open(ctx, "pkg.tar.zst", 0); err == nil {
		obj.Body.Close()
		t.Fatal("trusted a non-PEM file")
	}

	path := filepath.Join(dir, "proxy.pem")
	if err := os.WriteFile(path, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Open(ctx, "pkg.tar.zst", 0); err == nil || !strings.Contains(err.Error(), "proxy.pem") {
		t.Fatalf("invalid PEM should identify the file, got %v", err)
	}
	if err := os.WriteFile(path, ca, 0600); err != nil {
		t.Fatal(err)
	}
	obj, err := f.Open(ctx, "pkg.tar.zst", 4)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(obj.Body)
	obj.Body.Close()
	if err != nil || string(data) != "ware" || obj.Start != 4 || obj.Size != 8 {
		t.Fatalf("resume got %q offset %d size %d: %v", data, obj.Start, obj.Size, err)
	}
	if res, err := http.DefaultClient.Get(srv.URL); err == nil {
		res.Body.Close()
		t.Fatal("download CA leaked into the default HTTP client")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if obj, err := f.Open(ctx, "pkg.tar.zst", 0); err == nil {
		obj.Body.Close()
		t.Fatal("removed certificate still trusted")
	}
}

// TestHTTPDoesNotReadCADir 验证损坏的证书配置不会阻止普通 HTTP 下载。
func TestHTTPDoesNotReadCADir(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bad.pem"), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := New(Config{Template: srv.URL, CADir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	obj, err := f.Open(context.Background(), "", 0)
	if err != nil {
		t.Fatal(err)
	}
	obj.Body.Close()
}
