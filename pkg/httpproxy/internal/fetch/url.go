package fetch

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// URLConfig 是「完整 URL 模板」驱动配置。
//
// 适用于对方给的是完整地址（含 OSS 预签名 query）的场景：
//
//	Template = "https://bucket.oss-cn-hangzhou.aliyuncs.com/fw/app.bin?OSSAccessKeyId=..&Expires=..&Signature=.."
//
// 不含 {key} 时视为固定地址（单文件测试最常用）；含 {key} 时做替换。
type URLConfig struct {
	BaseConfig
	Template string
}

// urlFetcher 直接按模板下载，不做任何签名。
type urlFetcher struct {
	cfg    URLConfig
	client *http.Client
}

// newURL 创建 URL 模板驱动。
func newURL(cfg URLConfig) (Fetcher, error) {
	if cfg.Template == "" {
		return nil, fmt.Errorf("httpproxy: url driver requires template")
	}
	return &urlFetcher{
		cfg:    cfg,
		client: &http.Client{Transport: transport(cfg.DialTimeout, cfg.ReadTimeout, nil)},
	}, nil
}

// Open 实现 Fetcher。
func (f *urlFetcher) Open(ctx context.Context, key string, offset int64) (*Object, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.resolve(key), nil)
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

// Close 实现 Fetcher。
func (f *urlFetcher) Close() error {
	f.client.CloseIdleConnections()
	return nil
}

// resolve 把 key 代入模板。
//
// 不含 {key} 时直接使用模板（固定地址，单文件测试最省事）；
// 含 {key} 时替换为经过路径转义的 key。
func (f *urlFetcher) resolve(key string) string {
	if !strings.Contains(f.cfg.Template, "{key}") {
		return f.cfg.Template
	}
	esc := url.PathEscape(strings.TrimLeft(key, "/"))
	return strings.ReplaceAll(f.cfg.Template, "{key}", esc)
}
