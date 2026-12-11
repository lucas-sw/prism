package server

import (
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// FileEntry 是文件浏览器的一行。
type FileEntry struct {
	Key   string    `json:"key"`
	Size  int64     `json:"size"`
	MTime time.Time `json:"mtime"`
	// Source 是 "usb" 或 "cache"。
	Source string `json:"source"`
}

// FileBrowser 为 /files 与 /api/files 提供数据。
type FileBrowser struct {
	// USB 是 U 盘挂载目录；空表示没有本地源。
	USB string
	// Cached 返回已缓存对象（由 store 提供）。
	Cached func() ([]FileEntry, error)
}

// files 汇总可见文件（USB 目录 + 已缓存对象）。
func (b *FileBrowser) files() ([]FileEntry, error) {
	var out []FileEntry
	seen := map[string]bool{}

	if b.USB != "" {
		_ = filepath.WalkDir(b.USB, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if path != b.USB && strings.Count(strings.TrimPrefix(path, b.USB), string(os.PathSeparator)) >= 3 {
					return filepath.SkipDir
				}
				return nil
			}
			rel, err := filepath.Rel(b.USB, path)
			if err != nil || strings.HasPrefix(rel, "..") {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			out = append(out, FileEntry{Key: rel, Size: info.Size(), MTime: info.ModTime(), Source: "usb"})
			seen[rel] = true
			return nil
		})
	}

	if b.Cached != nil {
		cached, err := b.Cached()
		if err != nil {
			return nil, err
		}
		for _, c := range cached {
			if seen[c.Key] {
				continue
			}
			c.Source = "cache"
			out = append(out, c)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// ServeFiles 输出 HTML 文件列表。
func (h *Handler) ServeFiles(w http.ResponseWriter, r *http.Request) {
	list, err := h.Files.files()
	if err != nil {
		http.Error(w, "list failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = pageTmpl.Execute(w, pageData{Files: list, Upload: h.Uploader != nil})
}

// ServeFilesJSON 输出 JSON 列表（供脚本消费）。
func (h *Handler) ServeFilesJSON(w http.ResponseWriter, r *http.Request) {
	list, err := h.Files.files()
	if err != nil {
		http.Error(w, "list failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(list)
}

// pageData 是渲染 /files 的数据。
type pageData struct {
	Files  []FileEntry
	Upload bool
}

// pageTmpl 是极简文件列表页。
var pageTmpl = template.Must(template.New("files").Funcs(template.FuncMap{
	"size": humanSize,
}).Parse(`<!doctype html>
<html><head><meta charset="utf-8"><title>httpproxy files</title>
<style>
body{font:14px/1.6 system-ui,sans-serif;margin:2rem;color:#222}
table{border-collapse:collapse;width:100%;max-width:900px}
th,td{text-align:left;padding:.4rem .6rem;border-bottom:1px solid #eee}
th{color:#666;font-weight:500}
td.n{text-align:right;font-variant-numeric:tabular-nums}
a{color:#0a7;text-decoration:none}a:hover{text-decoration:underline}
.tag{font-size:12px;color:#888;border:1px solid #ddd;border-radius:4px;padding:0 4px}
</style></head><body>
<h3>可下载文件（{{len .Files}}）</h3>
{{if .Upload}}
<form method="post" action="/api/upload" enctype="multipart/form-data" style="margin:1rem 0">
  <input type="file" name="file" required>
  <input type="text" name="key" placeholder="保存为（可选）">
  <input type="password" name="token" placeholder="上传 token" required>
  <button type="submit">上传</button>
</form>
{{end}}
<table><tr><th>文件</th><th>来源</th><th class=n>大小</th><th>修改时间</th></tr>
{{range .Files}}<tr>
<td><a href="/f/{{.Key}}">{{.Key}}</a></td>
<td><span class="tag">{{.Source}}</span></td>
<td class=n>{{size .Size}}</td>
<td>{{.MTime.Format "2006-01-02 15:04"}}</td>
</tr>{{else}}<tr><td colspan=4>暂无文件</td></tr>{{end}}
</table>
<p style="color:#999">USB 文件首次下载后会复制进本地缓存，之后可拔盘。</p>
</body></html>`))

// humanSize 把字节转成可读单位。
func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
