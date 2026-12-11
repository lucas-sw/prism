// Package obs 是华为云 OBS 上游驱动。
package obs

import (
	"context"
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

// Config 是华为云 OBS 驱动配置。
type Config struct {
	origin.BaseConfig
	Endpoint  string // obs.cn-north-4.myhuaweicloud.com
	Bucket    string
	AccessKey string
	SecretKey string
	Prefix    string
}

// Fetcher 通过 S3 V2 风格查询串签名访问华为云 OBS。
//
// OBS 兼容 S3 API：签名放在查询串（AWSAccessKeyId/Expires/Signature），
// 因此 Range 与普通 GET 一样由服务端处理。
type Fetcher struct {
	cfg    Config
	client *http.Client
}

var _ contract.Fetcher = (*Fetcher)(nil)

// New 创建 OBS 驱动。
func New(cfg Config) (*Fetcher, error) {
	cfg.SetDefaults()
	if cfg.Endpoint == "" || cfg.Bucket == "" || cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, fmt.Errorf("httpproxy: obs requires endpoint, bucket, access_key and secret_key")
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

// presign 生成 S3 V2 查询串签名。
func (f *Fetcher) presign(key string) string {
	object := "/" + f.cfg.Prefix + strings.TrimLeft(key, "/")
	expires := time.Now().Add(f.cfg.Expires).Unix()

	sts := "GET\n\n\n" + strconv.FormatInt(expires, 10) + "\n/" + f.cfg.Bucket + object
	sig := origin.HMACSHA1B64(f.cfg.SecretKey, sts)

	q := url.Values{}
	q.Set("AWSAccessKeyId", f.cfg.AccessKey)
	q.Set("Expires", strconv.FormatInt(expires, 10))
	q.Set("Signature", sig)

	host := f.cfg.Bucket + "." + f.cfg.Endpoint
	return origin.Scheme(f.cfg.UseSSL) + "://" + host + object + "?" + q.Encode()
}
