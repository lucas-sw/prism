package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/lucas-sw/prism/pkg/httpproxy/internal/observe"
)

// WebProxy 是内置的「网页/文件下载代理」：按 ?url= 透传任意公网地址。
//
// 不做缓存（缓存路径是 /f/<key>）；只做转发与安全校验。
type WebProxy struct {
	// Client 为空时用默认 Transport（10s 建连、60s 响应头）。
	Client *http.Client
	// AllowPrivate 为真时允许访问内网/回环地址（默认拒绝，防 SSRF）。
	AllowPrivate bool
}

// serveProxy 处理 GET/HEAD /proxy?url=<encoded>。
func (h *Handler) serveProxy(w http.ResponseWriter, r *http.Request) {
	if h.Web == nil {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	raw := r.URL.Query().Get("url")
	if raw == "" {
		http.Error(w, "missing url", http.StatusBadRequest)
		return
	}
	target, err := url.Parse(raw)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		http.Error(w, "invalid url", http.StatusBadRequest)
		return
	}

	client := h.Web.Client
	if client == nil {
		client = &http.Client{Transport: defaultWebTransport(), Timeout: 0}
	}
	// 逐跳校验：重定向目标同样要过 SSRF 检查。
	checked := *client
	checked.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		return h.checkTarget(req.Context(), req.URL, h.Web.AllowPrivate)
	}
	if err := h.checkTarget(r.Context(), target, h.Web.AllowPrivate); err != nil {
		http.Error(w, "target not allowed", http.StatusForbidden)
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), r.Method, target.String(), nil)
	if err != nil {
		http.Error(w, "invalid url", http.StatusBadRequest)
		return
	}
	// 透传与下载相关的头，其余一律不带（避免把客户端 Cookie 带到目标站）。
	for _, k := range []string{"Range", "If-Range", "If-None-Match", "If-Modified-Since"} {
		if v := r.Header.Get(k); v != "" {
			req.Header.Set(k, v)
		}
	}
	req.Header.Set("User-Agent", "prism-httpproxy")

	start := time.Now()
	resp, err := checked.Do(req)
	if err != nil {
		http.Error(w, "upstream failed", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	for _, k := range []string{
		"Content-Type", "Content-Length", "Content-Range", "Content-Disposition",
		"Accept-Ranges", "ETag", "Last-Modified", "Cache-Control",
	} {
		if v := resp.Header.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)

	var n int64
	if r.Method != http.MethodHead {
		n, _ = io.Copy(w, resp.Body)
	}
	if h.Ctr != nil && n > 0 {
		h.Ctr.Bytes.Add(n)
	}
	if h.Obs != nil {
		h.Obs.Request(observe.RequestEvent{
			Key: target.String(), Status: resp.StatusCode, Bytes: n,
			Dur: time.Since(start),
		})
	}
}

// checkTarget 拒绝非 http(s)、非法主机与内网地址（防 SSRF）。
func (h *Handler) checkTarget(ctx context.Context, u *url.URL, allowPrivate bool) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("scheme %q not allowed", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("empty host")
	}
	if allowPrivate {
		return nil
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return err
	}
	for _, ip := range ips {
		if isPrivateIP(ip.IP) {
			return fmt.Errorf("private address %s not allowed", ip.IP)
		}
	}
	return nil
}

// isPrivateIP 判断回环/私有/链路本地/未指定地址。
func isPrivateIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified()
}

// defaultWebTransport 是 /proxy 的默认连接池。
func defaultWebTransport() *http.Transport {
	return &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		ResponseHeaderTimeout: 60 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		ForceAttemptHTTP2:     true,
	}
}

// isProxyPath 判断是否是代理入口。
func isProxyPath(p string) bool { return p == "/proxy" || strings.HasPrefix(p, "/proxy/") }
