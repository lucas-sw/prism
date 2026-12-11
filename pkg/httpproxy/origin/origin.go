// Package origin 是云存储驱动的公共配置与签名工具。
package origin

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"time"
)

// BaseConfig 是各云厂商共用的连接与签名参数。
type BaseConfig struct {
	UseSSL      bool
	Expires     time.Duration
	DialTimeout time.Duration
	ReadTimeout time.Duration
}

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

// Scheme 返回 http/https。
func Scheme(ssl bool) string {
	if ssl {
		return "https"
	}
	return "http"
}

// HMACSHA1 返回 HMAC-SHA1 原始字节。
func HMACSHA1(key, data string) []byte {
	m := hmac.New(sha1.New, []byte(key))
	m.Write([]byte(data))
	return m.Sum(nil)
}

// HMACSHA1B64 返回 HMAC-SHA1 的 base64。
func HMACSHA1B64(key, data string) string {
	return base64.StdEncoding.EncodeToString(HMACSHA1(key, data))
}

// HMACSHA1Hex 返回 HMAC-SHA1 的十六进制。
func HMACSHA1Hex(key, data string) string {
	return hex.EncodeToString(HMACSHA1(key, data))
}

// HMACSHA256 返回 HMAC-SHA256 原始字节。
func HMACSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

// SHA1Hex 返回 SHA1 十六进制。
func SHA1Hex(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// SHA256Hex 返回 SHA256 十六进制。
func SHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
