// Package oss 是阿里云 OSS 上游驱动。
package oss

import "time"

// Config 是阿里云 OSS 驱动配置。
type Config struct {
	Endpoint  string
	Bucket    string
	AccessKey string
	SecretKey string
	Prefix    string

	UseSSL             bool
	InsecureSkipVerify bool
	CAFile             string
	CADir              string // HTTPS 回源时追加信任此目录内的 PEM 证书
	Expires            time.Duration
	DialTimeout        time.Duration
	ReadTimeout        time.Duration
}

// SetDefaults 填充默认值。
func (c *Config) SetDefaults() {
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
