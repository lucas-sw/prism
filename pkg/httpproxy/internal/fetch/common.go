package fetch

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"net"
	"net/http"
	"time"
)

// BaseConfig 是各云厂商共用的连接与签名参数。
type BaseConfig struct {
	// UseSSL 默认 true。
	UseSSL bool
	// Expires 是预签名有效期，默认 10m。
	Expires time.Duration
	// DialTimeout / ReadTimeout 默认 10s / 60s。
	DialTimeout time.Duration
	ReadTimeout time.Duration
}

// fields 返回可修改的字段指针（供默认值填充）。
func (b *BaseConfig) fields() *BaseConfig { return b }

// SetDefaults 填充公共默认值。
func (b *BaseConfig) SetDefaults() {
	if !b.UseSSL {
		b.UseSSL = true
	}
	if b.Expires <= 0 {
		b.Expires = 10 * time.Minute
	}
	if b.DialTimeout <= 0 {
		b.DialTimeout = 10 * time.Second
	}
	if b.ReadTimeout <= 0 {
		b.ReadTimeout = 60 * time.Second
	}
}

// transport 构造带超时与 TLS 的 Transport。
func transport(dial, read time.Duration, tlsCfg *tls.Config) *http.Transport {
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

// scheme 返回 http/https。
func scheme(ssl bool) string {
	if ssl {
		return "https"
	}
	return "http"
}

// hmacSHA1 返回 HMAC-SHA1 原始字节。
func hmacSHA1(key, data string) []byte {
	m := hmac.New(sha1.New, []byte(key))
	m.Write([]byte(data))
	return m.Sum(nil)
}

// hmacSHA1B64 返回 HMAC-SHA1 的 base64。
func hmacSHA1B64(key, data string) string {
	return base64.StdEncoding.EncodeToString(hmacSHA1(key, data))
}

// hmacSHA1Hex 返回 HMAC-SHA1 的十六进制。
func hmacSHA1Hex(key, data string) string {
	return hex.EncodeToString(hmacSHA1(key, data))
}

// hmacSHA256 返回 HMAC-SHA256 原始字节。
func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

// sha1Hex 返回 SHA1 十六进制。
func sha1Hex(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// sha256Hex 返回 SHA256 十六进制。
func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
