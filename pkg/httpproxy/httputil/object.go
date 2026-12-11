// Package httputil 是上游 HTTP 响应的公共转换工具。
package httputil

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lucas-sw/prism/pkg/httpproxy/contract"
)

// BuildObject 把上游响应变成 contract.Object，并按状态码分类错误。
func BuildObject(resp *http.Response) (*contract.Object, error) {
	switch {
	case resp.StatusCode == http.StatusPartialContent:
		total, start, err := ParseContentRange(resp.Header.Get("Content-Range"))
		if err != nil {
			resp.Body.Close()
			return nil, fmt.Errorf("%w: %v", contract.ErrTransient, err)
		}
		return &contract.Object{
			Body: resp.Body, Size: total, Start: start,
			ETag:    resp.Header.Get("ETag"),
			ModTime: ParseHTTPTime(resp.Header.Get("Last-Modified")),
		}, nil
	case resp.StatusCode == http.StatusOK:
		return &contract.Object{
			Body: resp.Body, Size: resp.ContentLength, Start: 0,
			ETag:    resp.Header.Get("ETag"),
			ModTime: ParseHTTPTime(resp.Header.Get("Last-Modified")),
		}, nil
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		resp.Body.Close()
		return nil, fmt.Errorf("%w: status %d", contract.ErrNotFound, resp.StatusCode)
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized:
		resp.Body.Close()
		return nil, fmt.Errorf("%w: status %d", contract.ErrForbidden, resp.StatusCode)
	default:
		resp.Body.Close()
		return nil, fmt.Errorf("%w: status %d", contract.ErrTransient, resp.StatusCode)
	}
}

// ParseContentRange 解析 "bytes 100-199/1000"。
func ParseContentRange(v string) (total, start int64, err error) {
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

// ParseHTTPTime 解析 Last-Modified。
func ParseHTTPTime(v string) time.Time {
	if v == "" {
		return time.Time{}
	}
	t, _ := http.ParseTime(v)
	return t
}
