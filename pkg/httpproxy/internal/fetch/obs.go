package fetch

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// OBSConfig 是华为云 OBS 驱动配置。
type OBSConfig struct {
	BaseConfig
	Endpoint  string // obs.cn-north-4.myhuaweicloud.com
	Bucket    string
	AccessKey string
	SecretKey string
	Prefix    string
}

// obsFetcher 通过 S3 V2 风格查询串签名访问华为云 OBS。
//
// OBS 兼容 S3 API：签名放在查询串（AWSAccessKeyId/Expires/Signature），
// 因此 Range 与普通 GET 一样由服务端处理。
type obsFetcher struct {
	cfg    OBSConfig
	client *http.Client
}

// newOBS 创建 OBS 驱动。
func newOBS(cfg OBSConfig) (Fetcher, error) {
	if cfg.Endpoint == "" || cfg.Bucket == "" || cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, fmt.Errorf("httpproxy: obs requires endpoint, bucket, access_key and secret_key")
	}
	return &obsFetcher{
		cfg:    cfg,
		client: &http.Client{Transport: transport(cfg.DialTimeout, cfg.ReadTimeout, nil)},
	}, nil
}

// Open 实现 Fetcher。
func (f *obsFetcher) Open(ctx context.Context, key string, offset int64) (*Object, error) {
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
func (f *obsFetcher) Close() error {
	f.client.CloseIdleConnections()
	return nil
}

// presign 生成 S3 V2 查询串签名。
func (f *obsFetcher) presign(key string) string {
	object := "/" + f.cfg.Prefix + strings.TrimLeft(key, "/")
	expires := time.Now().Add(f.cfg.Expires).Unix()

	sts := "GET\n\n\n" + strconv.FormatInt(expires, 10) + "\n/" + f.cfg.Bucket + object
	sig := hmacSHA1B64(f.cfg.SecretKey, sts)

	q := url.Values{}
	q.Set("AWSAccessKeyId", f.cfg.AccessKey)
	q.Set("Expires", strconv.FormatInt(expires, 10))
	q.Set("Signature", sig)

	host := f.cfg.Bucket + "." + f.cfg.Endpoint
	return scheme(f.cfg.UseSSL) + "://" + host + object + "?" + q.Encode()
}
