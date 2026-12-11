package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// TestFileBrowser：HTML 与 JSON 都能列出 USB 与缓存文件。
func TestFileBrowser(t *testing.T) {
	usb := t.TempDir()
	if err := os.WriteFile(filepath.Join(usb, "pkg.bin"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	fb := &FileBrowser{
		USB: usb,
		Cached: func() ([]FileEntry, error) {
			return []FileEntry{{Key: "cached.bin", Size: 3}}, nil
		},
	}
	h := &Handler{Files: fb}
	ts := httptest.NewServer(h)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/files")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var list []FileEntry
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("len=%d, want 2: %+v", len(list), list)
	}
	// 排序后 cached.bin 在前，pkg.bin 在后
	if list[0].Key != "cached.bin" || list[0].Source != "cache" {
		t.Fatalf("cache 项错误: %+v", list[0])
	}
	if list[1].Key != "pkg.bin" || list[1].Source != "usb" {
		t.Fatalf("usb 项错误: %+v", list[1])
	}

	// HTML 页面
	r2, err := http.Get(ts.URL + "/files")
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Body.Close()
	if r2.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", r2.StatusCode)
	}
}
