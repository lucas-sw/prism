package httputil

import (
	"crypto/tls"
	"net"
	"net/http"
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
