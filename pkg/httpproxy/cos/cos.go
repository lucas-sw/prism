// Package cos 是腾讯云 COS 上游驱动。
package cos

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lucas-sw/prism/pkg/httpproxy/contract"
	"github.com/lucas-sw/prism/pkg/httpproxy/httputil"
	"github.com/lucas-sw/prism/pkg/httpproxy/origin"
)

// Config 是腾讯云 COS 驱动配置。
type Config struct {
	origin.BaseConfig
	Bucket    string
	Region    string
	SecretID  string
	SecretKey string
	// Endpoint 可选：默认 <bucket>.cos.<region>.myqcloud.com。
	Endpoint string
	Prefix   string
}

// Fetcher 通过预签名 URL 访问腾讯云 COS。
type Fetcher struct {
	cfg    Config
	client *http.Client
}

var _ contract.Fetcher = (*Fetcher)(nil)

// New 创建 COS 驱动。
func New(cfg Config) (*Fetcher, error) {
	cfg.SetDefaults()
	if cfg.Bucket == "" || cfg.Region == "" || cfg.SecretID == "" || cfg.SecretKey == "" {
		return nil, fmt.Errorf("httpproxy: cos requires bucket, region, secret_id and secret_key")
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

// presign 生成 COS 预签名 URL（q-sign-algorithm=sha1）。
func (f *Fetcher) presign(key string) string {
	host := f.cfg.Endpoint
	if host == "" {
		host = f.cfg.Bucket + ".cos." + f.cfg.Region + ".myqcloud.com"
	}
	object := "/" + f.cfg.Prefix + strings.TrimLeft(key, "/")

	now := time.Now()
	start, end := now.Unix(), now.Add(f.cfg.Expires).Unix()
	keyTime := fmt.Sprintf("%d;%d", start, end)

	signKey := origin.HMACSHA1Hex(f.cfg.SecretKey, keyTime)
	httpString := "get\n" + object + "\n\n\n"
	stringToSign := "sha1\n" + keyTime + "\n" + origin.SHA1Hex(httpString) + "\n"
	sig := origin.HMACSHA1Hex(signKey, stringToSign)

	q := fmt.Sprintf("q-sign-algorithm=sha1&q-ak=%s&q-sign-time=%s&q-key-time=%s&q-header-list=&q-url-param-list=&q-signature=%s",
		f.cfg.SecretID, keyTime, keyTime, sig)
	return origin.Scheme(f.cfg.UseSSL) + "://" + host + object + "?" + q
}
