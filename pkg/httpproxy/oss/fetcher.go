package oss

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"os"
	"strconv"

	"github.com/lucas-sw/prism/pkg/httpproxy/contract"
	"github.com/lucas-sw/prism/pkg/httpproxy/httputil"
)

// Fetcher 通过「预签名 URL + Range」访问阿里云 OSS。
type Fetcher struct {
	cfg    Config
	client *http.Client
}

// New 创建 OSS 驱动。
func New(cfg Config) (*Fetcher, error) {
	if cfg.Endpoint == "" || cfg.Bucket == "" {
		return nil, fmt.Errorf("httpproxy: oss requires endpoint and bucket")
	}
	if cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, fmt.Errorf("httpproxy: oss requires access_key and secret_key")
	}
	cfg.SetDefaults()
	tlsCfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: cfg.CADir == "" && cfg.InsecureSkipVerify, //nolint:gosec // 仅兼容未配置证书目录的旧调用
	}
	if cfg.CAFile != "" {
		pem, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, fmt.Errorf("httpproxy: read CA file: %w", err)
		}
		// 单独使用 CAFile 保留原信任范围，配合证书目录时也要包含系统根。
		pool := x509.NewCertPool()
		if cfg.CADir != "" {
			pool, err = x509.SystemCertPool()
			if err != nil {
				return nil, fmt.Errorf("httpproxy: load system roots: %w", err)
			}
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("httpproxy: no valid certificate in CA file")
		}
		tlsCfg.RootCAs = pool
	}
	tr := httputil.NewTransport(cfg.DialTimeout, cfg.ReadTimeout, tlsCfg)
	return &Fetcher{cfg: cfg, client: &http.Client{Transport: tr}}, nil
}

// Open 实现 contract.Fetcher。
func (f *Fetcher) Open(ctx context.Context, key string, offset int64) (*contract.Object, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.presign(key), nil)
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

// Close 释放空闲连接。
func (f *Fetcher) Close() error {
	f.client.CloseIdleConnections()
	return nil
}
