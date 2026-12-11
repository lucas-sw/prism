package fetch

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// ossFetcher 通过「预签名 URL + Range」访问阿里云 OSS。
type ossFetcher struct {
	cfg    OSSConfig
	client *http.Client
}

// newOSS 创建 OSS 驱动。
func newOSS(cfg OSSConfig) (Fetcher, error) {
	if cfg.Endpoint == "" || cfg.Bucket == "" {
		return nil, fmt.Errorf("httpproxy: oss requires endpoint and bucket")
	}
	if cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, fmt.Errorf("httpproxy: oss requires access_key and secret_key")
	}
	tlsCfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: cfg.InsecureSkipVerify, //nolint:gosec // 自签证书场景显式开启
	}
	if cfg.CAFile != "" {
		pem, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, fmt.Errorf("httpproxy: read CA file: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("httpproxy: no valid certificate in CA file")
		}
		tlsCfg.RootCAs = pool
	}
	tr := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: cfg.DialTimeout}).DialContext,
		TLSClientConfig:       tlsCfg,
		ResponseHeaderTimeout: cfg.ReadTimeout,
		IdleConnTimeout:       90 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &ossFetcher{cfg: cfg, client: &http.Client{Transport: tr}}, nil
}

// Open 实现 Fetcher。
func (f *ossFetcher) Open(ctx context.Context, key string, offset int64) (*Object, error) {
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

// Close 释放空闲连接。
func (f *ossFetcher) Close() error {
	f.client.CloseIdleConnections()
	return nil
}

// presign 生成 OSS V1 预签名 GET URL。
func (f *ossFetcher) presign(key string) string {
	scheme := "https"
	if !f.cfg.UseSSL {
		scheme = "http"
	}
	object := f.cfg.Prefix + strings.TrimLeft(key, "/")
	expires := time.Now().Add(f.cfg.Expires).Unix()

	resource := "/" + f.cfg.Bucket + "/" + object
	stringToSign := "GET\n\n\n" + strconv.FormatInt(expires, 10) + "\n" + resource
	mac := hmac.New(sha1.New, []byte(f.cfg.SecretKey))
	mac.Write([]byte(stringToSign))
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	q := url.Values{}
	q.Set("OSSAccessKeyId", f.cfg.AccessKey)
	q.Set("Expires", strconv.FormatInt(expires, 10))
	q.Set("Signature", sig)

	return fmt.Sprintf("%s://%s.%s/%s?%s", scheme, f.cfg.Bucket, f.cfg.Endpoint, object, q.Encode())
}

// SetDefaults 填充默认值。
func (c *OSSConfig) SetDefaults() {
	if !c.UseSSL {
		c.UseSSL = true
	}
	if c.Expires <= 0 {
		c.Expires = 10 * time.Minute
	}
	if c.DialTimeout <= 0 {
		c.DialTimeout = 10 * time.Second
	}
	if c.ReadTimeout <= 0 {
		c.ReadTimeout = 60 * time.Second
	}
}
