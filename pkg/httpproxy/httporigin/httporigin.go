// Package httporigin 是明文 HTTP 源站驱动。
package httporigin

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lucas-sw/prism/pkg/httpproxy/contract"
	"github.com/lucas-sw/prism/pkg/httpproxy/httputil"
	"github.com/lucas-sw/prism/pkg/httpproxy/origin"
)

// Config 是明文 HTTP 源站配置。
type Config struct {
	origin.BaseConfig
	Base string
}

// Fetcher 是明文 HTTP 源站驱动。
type Fetcher struct {
	base   string
	client *http.Client
}

var _ contract.Fetcher = (*Fetcher)(nil)

// New 创建 HTTP 驱动。
func New(cfg Config) (*Fetcher, error) {
	cfg.SetDefaults()
	if cfg.Base == "" {
		return nil, fmt.Errorf("httpproxy: http driver requires base")
	}
	tr := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: cfg.DialTimeout}).DialContext,
		ResponseHeaderTimeout: cfg.ReadTimeout,
		IdleConnTimeout:       90 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &Fetcher{
		base:   strings.TrimRight(cfg.Base, "/"),
		client: &http.Client{Transport: tr},
	}, nil
}

// Open 实现 Fetcher。
func (f *Fetcher) Open(ctx context.Context, key string, offset int64) (*contract.Object, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.base+"/"+strings.TrimLeft(key, "/"), nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", contract.ErrTransient, err)
	}
	if offset > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", contract.ErrTransient, err)
	}
	return httputil.BuildObject(resp)
}

// Close 释放空闲连接。
func (f *Fetcher) Close() error {
	f.client.CloseIdleConnections()
	return nil
}
