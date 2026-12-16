package httputil

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// NewTransport 构造带超时与 TLS 的 Transport。
func NewTransport(dial, read time.Duration, tlsCfg *tls.Config) *http.Transport {
	if tlsCfg == nil {
		tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	return &http.Transport{
		DialContext:           (&net.Dialer{Timeout: dial}).DialContext,
		TLSClientConfig:       tlsCfg,
		ResponseHeaderTimeout: read,
		IdleConnTimeout:       90 * time.Second,
		ForceAttemptHTTP2:     true,
	}
}

// DoWithCA 每次 HTTPS 回源时追加当前目录内的 PEM，证书轮换不影响其他请求。
// 目录缺失或没有 PEM 时复用原连接池，错误证书只影响本次下载。
func DoWithCA(client *http.Client, req *http.Request, dir string) (*http.Response, error) {
	if dir == "" || req.URL.Scheme != "https" {
		return client.Do(req)
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return client.Do(req)
	}
	if err != nil {
		return nil, fmt.Errorf("httpproxy: read CA directory: %w", err)
	}

	base, ok := client.Transport.(*http.Transport)
	if !ok {
		return nil, fmt.Errorf("httpproxy: unsupported download transport")
	}
	var roots *x509.CertPool
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.EqualFold(filepath.Ext(entry.Name()), ".pem") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("httpproxy: read CA certificate: %w", err)
		}
		if roots == nil {
			if base.TLSClientConfig != nil && base.TLSClientConfig.RootCAs != nil {
				roots = base.TLSClientConfig.RootCAs.Clone()
			} else {
				roots, err = x509.SystemCertPool()
				if err != nil {
					return nil, fmt.Errorf("httpproxy: load system roots: %w", err)
				}
			}
		}
		if !roots.AppendCertsFromPEM(data) {
			return nil, fmt.Errorf("httpproxy: no valid CA certificate in %q", entry.Name())
		}
	}
	if roots == nil {
		return client.Do(req)
	}

	tr := base.Clone()
	if tr.TLSClientConfig == nil {
		tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	tr.TLSClientConfig.RootCAs = roots
	tr.TLSClientConfig.InsecureSkipVerify = false
	tr.DisableKeepAlives = true
	c := *client
	c.Transport = tr
	return c.Do(req)
}
