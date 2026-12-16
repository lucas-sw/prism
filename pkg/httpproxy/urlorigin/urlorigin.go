// Package urlorigin 是完整 URL 模板驱动。
package urlorigin

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/lucas-sw/prism/pkg/httpproxy/contract"
	"github.com/lucas-sw/prism/pkg/httpproxy/httputil"
	"github.com/lucas-sw/prism/pkg/httpproxy/origin"
)

// Config 是「完整 URL 模板」驱动配置。
//
// 适用于对方给的是完整地址（含 OSS 预签名 query）的场景：
//
//	Template = "https://bucket.oss-cn-hangzhou.aliyuncs.com/fw/app.bin?OSSAccessKeyId=..&Expires=..&Signature=.."
//
// 不含 {key} 时视为固定地址（单文件测试最常用）；含 {key} 时做替换。
type Config struct {
	origin.BaseConfig
	Template string
	CADir    string // HTTPS 回源时追加信任此目录内的 PEM 证书
}

// Fetcher 直接按模板下载，不做任何签名。
type Fetcher struct {
	cfg    Config
	client *http.Client
}

var _ contract.Fetcher = (*Fetcher)(nil)

// New 创建 URL 模板驱动。
func New(cfg Config) (*Fetcher, error) {
	cfg.SetDefaults()
	if cfg.Template == "" {
		return nil, fmt.Errorf("httpproxy: url driver requires template")
	}
	return &Fetcher{
		cfg:    cfg,
		client: &http.Client{Transport: httputil.NewTransport(cfg.DialTimeout, cfg.ReadTimeout, nil)},
	}, nil
}

// Open 实现 Fetcher。
func (f *Fetcher) Open(ctx context.Context, key string, offset int64) (*contract.Object, error) {
	return f.OpenURL(ctx, f.resolve(key), offset)
}

// OpenURL 使用已匹配的完整地址下载，保留对象路径的分隔符。
func (f *Fetcher) OpenURL(ctx context.Context, target string, offset int64) (*contract.Object, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", contract.ErrTransient, err)
	}
	if offset > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
	}
	resp, err := httputil.DoWithCA(f.client, req, f.cfg.CADir)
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

// resolve 把 key 代入模板。
//
// 不含 {key} 时直接使用模板（固定地址，单文件测试最省事）；
// 含 {key} 时替换为经过路径转义的 key。
func (f *Fetcher) resolve(key string) string {
	if !strings.Contains(f.cfg.Template, "{key}") {
		return f.cfg.Template
	}
	esc := url.PathEscape(strings.TrimLeft(key, "/"))
	return strings.ReplaceAll(f.cfg.Template, "{key}", esc)
}
