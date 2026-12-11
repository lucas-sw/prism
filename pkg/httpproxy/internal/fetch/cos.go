package fetch

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// COSConfig 是腾讯云 COS 驱动配置。
type COSConfig struct {
	BaseConfig
	Bucket    string
	Region    string
	SecretID  string
	SecretKey string
	// Endpoint 可选：默认 <bucket>.cos.<region>.myqcloud.com。
	Endpoint string
	Prefix   string
}

// cosFetcher 通过预签名 URL 访问腾讯云 COS。
type cosFetcher struct {
	cfg    COSConfig
	client *http.Client
}

// newCOS 创建 COS 驱动。
func newCOS(cfg COSConfig) (Fetcher, error) {
	if cfg.Bucket == "" || cfg.Region == "" || cfg.SecretID == "" || cfg.SecretKey == "" {
		return nil, fmt.Errorf("httpproxy: cos requires bucket, region, secret_id and secret_key")
	}
	return &cosFetcher{
		cfg:    cfg,
		client: &http.Client{Transport: transport(cfg.DialTimeout, cfg.ReadTimeout, nil)},
	}, nil
}

// Open 实现 Fetcher。
func (f *cosFetcher) Open(ctx context.Context, key string, offset int64) (*Object, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.presign(key), nil)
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
func (f *cosFetcher) Close() error {
	f.client.CloseIdleConnections()
	return nil
}

// presign 生成 COS 预签名 URL（q-sign-algorithm=sha1）。
func (f *cosFetcher) presign(key string) string {
	host := f.cfg.Endpoint
	if host == "" {
		host = f.cfg.Bucket + ".cos." + f.cfg.Region + ".myqcloud.com"
	}
	object := "/" + f.cfg.Prefix + strings.TrimLeft(key, "/")

	now := time.Now()
	start, end := now.Unix(), now.Add(f.cfg.Expires).Unix()
	keyTime := fmt.Sprintf("%d;%d", start, end)

	signKey := hmacSHA1Hex(f.cfg.SecretKey, keyTime)
	httpString := "get\n" + object + "\n\n\n"
	stringToSign := "sha1\n" + keyTime + "\n" + sha1Hex(httpString) + "\n"
	sig := hmacSHA1Hex(signKey, stringToSign)

	q := fmt.Sprintf("q-sign-algorithm=sha1&q-ak=%s&q-sign-time=%s&q-key-time=%s&q-header-list=&q-url-param-list=&q-signature=%s",
		f.cfg.SecretID, keyTime, keyTime, sig)
	return scheme(f.cfg.UseSSL) + "://" + host + object + "?" + q
}
