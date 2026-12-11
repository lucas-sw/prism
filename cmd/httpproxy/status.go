package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// status 是 /status 的输出。
type status struct {
	Time       string      `json:"time"`
	Uptime     string      `json:"uptime"`
	Stats      interface{} `json:"stats"`
	CacheBytes int64       `json:"cache_bytes"`
	CacheFiles int         `json:"cache_files"`
}

// newStatusHandler 返回 /status 处理器（含缓存体积统计）。
func newStatusHandler(stats func() interface{}, cacheDir string, started time.Time) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		bytes, files := dirSize(cacheDir)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(status{
			Time:       time.Now().Format(time.RFC3339),
			Uptime:     time.Since(started).Truncate(time.Second).String(),
			Stats:      stats(),
			CacheBytes: bytes,
			CacheFiles: files,
		})
	}
}

// dirSize 统计目录下 .bin 的总大小与数量。
func dirSize(dir string) (int64, int) {
	var total int64
	var n int
	_ = filepath.WalkDir(filepath.Join(dir, "objects"), func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if filepath.Ext(d.Name()) != ".bin" {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
			n++
		}
		return nil
	})
	return total, n
}
