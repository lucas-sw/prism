package fetch

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// httpFetcher 是明文 HTTP 源站驱动。
type httpFetcher struct {
	base   string
	client *http.Client
}

// newHTTP 创建 HTTP 驱动。
func newHTTP(cfg HTTPConfig) (Fetcher, error) {
	if cfg.Base == "" {
		return nil, fmt.Errorf("httpproxy: http driver requires base")
	}
	tr := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: cfg.DialTimeout}).DialContext,
		ResponseHeaderTimeout: cfg.ReadTimeout,
		IdleConnTimeout:       90 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &httpFetcher{
		base:   strings.TrimRight(cfg.Base, "/"),
		client: &http.Client{Transport: tr},
	}, nil
}

// Open 实现 Fetcher。
func (f *httpFetcher) Open(ctx context.Context, key string, offset int64) (*Object, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.base+"/"+strings.TrimLeft(key, "/"), nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTransient, err)
	}
	if offset > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTransient, err)
	}
	return buildObject(resp)
}

// Close 释放空闲连接。
func (f *httpFetcher) Close() error {
	f.client.CloseIdleConnections()
	return nil
}

// buildObject 把上游响应变成 Object，并按状态码分类错误（两个驱动共用）。
func buildObject(resp *http.Response) (*Object, error) {
	switch {
	case resp.StatusCode == http.StatusPartialContent:
		total, start, err := parseContentRange(resp.Header.Get("Content-Range"))
		if err != nil {
			resp.Body.Close()
			return nil, fmt.Errorf("%w: %v", ErrTransient, err)
		}
		return &Object{
			Body: resp.Body, Size: total, Start: start,
			ETag:    resp.Header.Get("ETag"),
			ModTime: parseHTTPTime(resp.Header.Get("Last-Modified")),
		}, nil
	case resp.StatusCode == http.StatusOK:
		return &Object{
			Body: resp.Body, Size: resp.ContentLength, Start: 0,
			ETag:    resp.Header.Get("ETag"),
			ModTime: parseHTTPTime(resp.Header.Get("Last-Modified")),
		}, nil
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		resp.Body.Close()
		return nil, fmt.Errorf("%w: status %d", ErrNotFound, resp.StatusCode)
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized:
		resp.Body.Close()
		return nil, fmt.Errorf("%w: status %d", ErrForbidden, resp.StatusCode)
	default:
		resp.Body.Close()
		return nil, fmt.Errorf("%w: status %d", ErrTransient, resp.StatusCode)
	}
}

// parseContentRange 解析 "bytes 100-199/1000"。
func parseContentRange(v string) (total, start int64, err error) {
	const p = "bytes "
	if !strings.HasPrefix(v, p) {
		return 0, 0, fmt.Errorf("bad Content-Range %q", v)
	}
	rangePart, totalPart, ok := strings.Cut(strings.TrimPrefix(v, p), "/")
	if !ok {
		return 0, 0, fmt.Errorf("bad Content-Range %q", v)
	}
	s, _, ok := strings.Cut(rangePart, "-")
	if !ok {
		return 0, 0, fmt.Errorf("bad Content-Range %q", v)
	}
	start, err = strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("bad Content-Range %q", v)
	}
	total, err = strconv.ParseInt(totalPart, 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("bad Content-Range %q", v)
	}
	return total, start, nil
}

// parseHTTPTime 解析 Last-Modified。
func parseHTTPTime(v string) time.Time {
	if v == "" {
		return time.Time{}
	}
	t, _ := http.ParseTime(v)
	return t
}
