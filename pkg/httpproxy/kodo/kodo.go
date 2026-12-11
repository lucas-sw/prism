// Package kodo 是七牛云 Kodo 上游驱动。
package kodo

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/lucas-sw/prism/pkg/httpproxy/contract"
	"github.com/lucas-sw/prism/pkg/httpproxy/httputil"
	"github.com/lucas-sw/prism/pkg/httpproxy/origin"
)

// Config 是七牛云 Kodo 驱动配置。
type Config struct {
	origin.BaseConfig
	// Domain 是下载域名（如 https://cdn.example.com 或七牛测试域名）。
	Domain    string
	AccessKey string
	SecretKey string
	Prefix    string
}

// Fetcher 通过「私有下载 URL」访问七牛云。
type Fetcher struct {
	cfg    Config
	client *http.Client
}

var _ contract.Fetcher = (*Fetcher)(nil)

// New 创建七牛驱动。
func New(cfg Config) (*Fetcher, error) {
	cfg.SetDefaults()
	if cfg.Domain == "" || cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, fmt.Errorf("httpproxy: kodo requires domain, access_key and secret_key")
	}
	return &Fetcher{
		cfg:    cfg,
		client: &http.Client{Transport: httputil.NewTransport(cfg.DialTimeout, cfg.ReadTimeout, nil)},
	}, nil
}

// Open 实现 Fetcher。
func (f *Fetcher) Open(ctx context.Context, key string, offset int64) (*contract.Object, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.presign(key), nil)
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

// Close 实现 Fetcher。
func (f *Fetcher) Close() error {
	f.client.CloseIdleConnections()
	return nil
}

// presign 生成七牛私有下载 URL：?e=<deadline>&token=<ak>:<sign>。
func (f *Fetcher) presign(key string) string {
	path := "/" + f.cfg.Prefix + strings.TrimLeft(key, "/")
	deadline := time.Now().Add(f.cfg.Expires).Unix()

	sign := base64.URLEncoding.EncodeToString(origin.HMACSHA1(f.cfg.SecretKey, path+"?e="+strconv.FormatInt(deadline, 10)))

	domain := strings.TrimRight(f.cfg.Domain, "/")
	if !strings.HasPrefix(domain, "http://") && !strings.HasPrefix(domain, "https://") {
		domain = origin.Scheme(f.cfg.UseSSL) + "://" + domain
	}
	q := url.Values{}
	q.Set("e", strconv.FormatInt(deadline, 10))
	q.Set("token", f.cfg.AccessKey+":"+sign)
	return domain + path + "?" + q.Encode()
}
