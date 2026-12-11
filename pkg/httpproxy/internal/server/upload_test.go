package server

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// TestUpload：带 token 上传成功，落盘内容正确；无 token 403。
func TestUpload(t *testing.T) {
	dir := t.TempDir()
	h := &Handler{Uploader: &Uploader{Dir: dir, Token: "s3cret"}}
	ts := httptest.NewServer(h)
	defer ts.Close()

	body := &bytes.Buffer{}
	mw := multipart.NewWriter(body)
	fw, _ := mw.CreateFormFile("file", "pkg.bin")
	_, _ = fw.Write([]byte("firmware-bytes"))
	_ = mw.WriteField("key", "ota/pkg.bin")
	_ = mw.WriteField("token", "s3cret")
	_ = mw.Close()

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/upload", body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	got, err := os.ReadFile(filepath.Join(dir, "ota", "pkg.bin"))
	if err != nil || string(got) != "firmware-bytes" {
		t.Fatalf("落盘失败: %q err=%v", got, err)
	}

	// 无 token
	body2 := &bytes.Buffer{}
	mw2 := multipart.NewWriter(body2)
	fw2, _ := mw2.CreateFormFile("file", "x.bin")
	_, _ = fw2.Write([]byte("x"))
	_ = mw2.Close()
	req2, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/upload", body2)
	req2.Header.Set("Content-Type", mw2.FormDataContentType())
	r2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Body.Close()
	if r2.StatusCode != http.StatusForbidden {
		t.Fatalf("无 token status=%d, want 403", r2.StatusCode)
	}
}

// TestUploadPathEscape：带 .. 的 key 被拒绝。
func TestUploadPathEscape(t *testing.T) {
	dir := t.TempDir()
	h := &Handler{Uploader: &Uploader{Dir: dir, Token: "t"}}
	ts := httptest.NewServer(h)
	defer ts.Close()

	body := &bytes.Buffer{}
	mw := multipart.NewWriter(body)
	fw, _ := mw.CreateFormFile("file", "x")
	_, _ = fw.Write([]byte("x"))
	_ = mw.WriteField("key", "../escape.bin")
	_ = mw.WriteField("token", "t")
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/upload", body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400", resp.StatusCode)
	}
}
