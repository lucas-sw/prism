package server

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Uploader 是内置的 web 上传入口（类 FTP 的写能力）。
//
// 只在 Token 非空时工作；上传落到 Dir（通常是 U 盘挂载目录），
// 之后即可通过 /f/<key> 下载。
type Uploader struct {
	Dir      string
	Token    string
	MaxBytes int64 // 0 表示默认 4GiB
}

// ServeUpload 处理 POST /api/upload（multipart，字段名 file）。
func (h *Handler) ServeUpload(w http.ResponseWriter, r *http.Request) {
	up := h.Uploader
	if up == nil || up.Token == "" || up.Dir == "" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	max := up.MaxBytes
	if max <= 0 {
		max = 4 << 30
	}
	r.Body = http.MaxBytesReader(w, r.Body, max)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		http.Error(w, "bad multipart", http.StatusBadRequest)
		return
	}
	if !tokenOK(r, up.Token) {
		http.Error(w, "invalid token", http.StatusForbidden)
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "missing file", http.StatusBadRequest)
		return
	}
	defer file.Close()

	key := r.FormValue("key")
	if key == "" {
		key = header.Filename
	}
	key = strings.TrimSpace(strings.ReplaceAll(key, "\\", "/"))
	if key == "" || strings.Contains(key, "..") {
		http.Error(w, "bad key", http.StatusBadRequest)
		return
	}

	dst := filepath.Join(up.Dir, filepath.FromSlash(key))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		http.Error(w, "mkdir failed", http.StatusInternalServerError)
		return
	}
	tmp := fmt.Sprintf("%s.tmp-%d", dst, time.Now().UnixNano())
	out, err := os.Create(tmp)
	if err != nil {
		http.Error(w, "create failed", http.StatusInternalServerError)
		return
	}
	n, err := io.Copy(out, file)
	_ = out.Close()
	if err != nil {
		_ = os.Remove(tmp)
		http.Error(w, "write failed", http.StatusInternalServerError)
		return
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		http.Error(w, "rename failed", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"key": key, "size": n})
}

// tokenOK 常量时间比较 token（header 或 query 均可）。
func tokenOK(r *http.Request, want string) bool {
	got := r.Header.Get("X-Upload-Token")
	if got == "" {
		got = r.URL.Query().Get("token")
	}
	if got == "" {
		got = r.FormValue("token") // 浏览器表单
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}
