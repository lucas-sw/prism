// Package server 是 L1：把 Entry 状态翻译成 HTTP。
//
// 不 import bus：用窄接口解耦，避免 L1 → L2 → L1 的环。
package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lucas-sw/prism/pkg/httpproxy/contract"
)

// Bus 是编排层的窄接口。
type Bus interface {
	// Get 返回 Entry；第二个值为 true 表示冷却中。
	Get(key string) (contract.EntryReader, bool)
}

// Handler 处理 /f/<key>。
type Handler struct {
	Bus Bus
	// CacheKey 在访问缓存之前校验路由并区分不同源站。
	CacheKey func(string) (string, bool)
	Obs      contract.Observer
	Ctr      contract.Metrics
	// Web 非空时提供 /proxy?url= 的网页/文件下载代理。
	Web *WebProxy
	// Files 非空时提供 /files 与 /api/files 文件列表。
	Files *FileBrowser
	// Uploader 非空时提供 POST /api/upload 上传入口。
	Uploader *Uploader
}

// ServeHTTP 实现 http.Handler。
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// 上传是 POST，必须放在方法白名单之前。
	if h.Uploader != nil && r.URL.Path == "/api/upload" {
		h.ServeUpload(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if isProxyPath(r.URL.Path) {
		h.serveProxy(w, r)
		return
	}
	if h.Files != nil {
		switch r.URL.Path {
		case "/", "/files":
			h.ServeFiles(w, r)
			return
		case "/api/files":
			h.ServeFilesJSON(w, r)
			return
		}
	}
	key := strings.TrimPrefix(r.URL.Path, "/f/")
	if key == "" || strings.Contains(key, "..") || strings.ContainsRune(key, 0) {
		http.Error(w, "bad key", http.StatusBadRequest)
		return
	}

	cacheKey := key
	if h.CacheKey != nil {
		var ok bool
		cacheKey, ok = h.CacheKey(key)
		if !ok {
			http.NotFound(w, r)
			return
		}
	}
	start := time.Now()
	if h.Ctr != nil {
		h.Ctr.AddRequest()
	}
	// 请求开始就记一条，便于 tail 时看到「正在下什么」。
	if h.Obs != nil {
		h.Obs.Request(contract.RequestEvent{Key: key, Range: r.Header.Get("Range"), Status: 0})
	}
	e, cooling := h.Bus.Get(cacheKey)
	if cooling {
		w.Header().Set("Retry-After", "30")
		http.Error(w, "upstream failed recently", http.StatusServiceUnavailable)
		return
	}

	if err := e.Wait(r.Context()); err != nil {
		if r.Context().Err() != nil {
			return
		}
		http.Error(w, "upstream failed", statusOf(err))
		return
	}

	snap := e.Snapshot()
	if snap.ETag != "" {
		w.Header().Set("ETag", snap.ETag)
	}
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Type", "application/octet-stream")

	rangeHdr := r.Header.Get("Range")
	switch {
	case snap.Size < 0:
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		h.stream(w, r, e, 0, -1)
	case rangeHdr == "":
		w.Header().Set("Content-Length", strconv.FormatInt(snap.Size, 10))
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusOK)
		h.stream(w, r, e, 0, snap.Size-1)
	default:
		begin, end, err := ParseRange(rangeHdr, snap.Size)
		if err != nil {
			w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(snap.Size, 10))
			http.Error(w, "range not satisfiable", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Range", ContentRange(begin, end, snap.Size))
		w.Header().Set("Content-Length", strconv.FormatInt(end-begin+1, 10))
		w.WriteHeader(http.StatusPartialContent)
		if r.Method == http.MethodHead {
			return
		}
		h.stream(w, r, e, begin, end)
	}

	if h.Obs != nil {
		h.Obs.Request(contract.RequestEvent{
			Key: key, Range: rangeHdr, Bytes: snap.Size,
			TTFB: time.Since(start), Dur: time.Since(start),
		})
	}
}

// stream 把 [start,end] 边等边发给客户端；出错则断开连接。
func (h *Handler) stream(w http.ResponseWriter, r *http.Request, e contract.EntryReader, start, end int64) {
	n, err := io.Copy(w, e.Reader(start, end))
	if h.Ctr != nil && n > 0 {
		h.Ctr.AddBytes(n)
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		panic(http.ErrAbortHandler)
	}
}

// statusOf 把上游错误映射成状态码。
func statusOf(err error) int {
	if errors.Is(err, context.DeadlineExceeded) {
		return http.StatusGatewayTimeout
	}
	return http.StatusBadGateway
}
