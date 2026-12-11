// Package s3 是 S3 兼容存储上游驱动。
package s3

import (
	"context"
	"encoding/hex"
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

// Config 是 S3 兼容存储（AWS S3 / MinIO / 其他）的驱动配置。
type Config struct {
	origin.BaseConfig
	Endpoint  string // s3.amazonaws.com 或 minio:9000
	Bucket    string
	Region    string
	AccessKey string
	SecretKey string
	Prefix    string
	// PathStyle 为真时用 <endpoint>/<bucket>/<key>，否则 <bucket>.<endpoint>/<key>。
	PathStyle bool
}

// Fetcher 通过 SigV4 预签名 URL 访问 S3 兼容存储。
type Fetcher struct {
	cfg    Config
	client *http.Client
}

var _ contract.Fetcher = (*Fetcher)(nil)

// New 创建 S3 驱动。
func New(cfg Config) (*Fetcher, error) {
	cfg.SetDefaults()
	if cfg.Endpoint == "" || cfg.Bucket == "" || cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, fmt.Errorf("httpproxy: s3 requires endpoint, bucket, access_key and secret_key")
	}
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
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

// host 返回请求 Host。
func (f *Fetcher) host() string {
	if f.cfg.PathStyle {
		return f.cfg.Endpoint
	}
	return f.cfg.Bucket + "." + f.cfg.Endpoint
}

// objectPath 返回规范化对象路径。
func (f *Fetcher) objectPath(key string) string {
	p := "/" + f.cfg.Prefix + strings.TrimLeft(key, "/")
	if f.cfg.PathStyle {
		p = "/" + f.cfg.Bucket + p
	}
	return p
}

// presign 生成 SigV4 预签名 GET URL。
func (f *Fetcher) presign(key string) string {
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	date := now.Format("20060102")
	scope := date + "/" + f.cfg.Region + "/s3/aws4_request"
	objectPath := f.objectPath(key)

	q := url.Values{}
	q.Set("X-Amz-Algorithm", "AWS4-HMAC-SHA256")
	q.Set("X-Amz-Credential", f.cfg.AccessKey+"/"+scope)
	q.Set("X-Amz-Date", amzDate)
	q.Set("X-Amz-Expires", strconv.Itoa(int(f.cfg.Expires.Seconds())))
	q.Set("X-Amz-SignedHeaders", "host")

	canonicalHeaders := "host:" + f.host() + "\n"
	canonicalRequest := "GET\n" + objectPath + "\n" + q.Encode() + "\n" + canonicalHeaders + "\nhost\nUNSIGNED-PAYLOAD"
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + origin.SHA256Hex(canonicalRequest)

	kDate := origin.HMACSHA256([]byte("AWS4"+f.cfg.SecretKey), date)
	kRegion := origin.HMACSHA256(kDate, f.cfg.Region)
	kService := origin.HMACSHA256(kRegion, "s3")
	kSigning := origin.HMACSHA256(kService, "aws4_request")
	sig := hex.EncodeToString(origin.HMACSHA256(kSigning, stringToSign))

	q.Set("X-Amz-Signature", sig)
	return origin.Scheme(f.cfg.UseSSL) + "://" + f.host() + objectPath + "?" + q.Encode()
}
