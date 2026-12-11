package httpproxy

import (
	"fmt"
	"time"

	"github.com/lucas-sw/prism/pkg/httpproxy/internal/fetch"
)

// Config 是对外的全部配置。
type Config struct {
	// CacheDir 是缓存根目录，必填。
	CacheDir string
	// MaxSize 是缓存上限（字节），0 表示不限。
	MaxSize int64
	// Log 为真时输出结构化日志。
	Log bool
	// WebProxy 为真时启用内置 /proxy?url= 网页/文件下载代理（默认关闭）。
	WebProxy bool
	// AllowPrivateTargets 允许 /proxy 访问内网/回环地址（默认拒绝，防 SSRF）。
	AllowPrivateTargets bool
	// WebUI 为真时提供 /files 与 /api/files 文件列表（只读，默认关闭）。
	WebUI bool
	// UploadDir 非空时启用 POST /api/upload，文件落到该目录（通常为 U 盘挂载点）。
	UploadDir string
	// UploadToken 是上传鉴权 token；为空时上传关闭。
	UploadToken string
	// MaxUploadBytes 是单次上传上限，默认 4GiB。
	MaxUploadBytes int64
	// Upstream 是 worker 的上游驱动，必填。
	Upstream Upstream
	// Observer 接收代理运行事件（请求 / 回源 / 状态）；为空时用 Noop。
	// 传了 Observer 时 Log 不再生效（由调用方自行决定如何记录）。
	Observer Observer
}

// Upstream 选择 worker 从哪拉文件。
//
// Driver 为空时走默认方式（http，直接访问 Base）。
type Upstream struct {
	// Driver 是驱动名：oss / cos / obs / kodo / s3 / http。
	Driver string
	OSS    OSS
	COS    COS
	OBS    OBS
	Kodo   Kodo
	S3     S3
	URL    URLOrigin
	File   FileOrigin
	HTTP   HTTPOrigin
}

// OSS 是阿里云 OSS 驱动配置（worker → 上游，走 TLS）。
type OSS = fetch.OSSConfig

// HTTPOrigin 是明文 HTTP 源站配置（默认方式）。
type HTTPOrigin = fetch.HTTPConfig

// COS 是腾讯云 COS 驱动配置。
type COS = fetch.COSConfig

// OBS 是华为云 OBS 驱动配置。
type OBS = fetch.OBSConfig

// Kodo 是七牛云 Kodo 驱动配置。
type Kodo = fetch.KodoConfig

// S3 是 S3 兼容存储驱动配置（AWS / MinIO 等）。
type S3 = fetch.S3Config

// URLOrigin 是「完整 URL 模板」驱动配置（适用于预签名 URL）。
type URLOrigin = fetch.URLConfig

// FileOrigin 是本地目录（U 盘 / 挂载盘）驱动配置。
type FileOrigin = fetch.FileConfig

// BaseConfig 是各驱动共用的连接与签名参数。
type BaseConfig = fetch.BaseConfig

// 内部默认值。
const (
	defaultExpires = 10 * time.Minute
	defaultDial    = 10 * time.Second
	defaultRead    = 60 * time.Second
)

// withDefaults 填充默认值。
func (c *Config) withDefaults() {
	switch c.Upstream.Driver {
	case "oss":
		c.Upstream.OSS.SetDefaults()
	case "cos":
		c.Upstream.COS.SetDefaults()
	case "obs":
		c.Upstream.OBS.SetDefaults()
	case "kodo":
		c.Upstream.Kodo.SetDefaults()
	case "s3":
		c.Upstream.S3.SetDefaults()
	case "url":
		c.Upstream.URL.SetDefaults()
	case "file", "usb":
		c.Upstream.File.SetDefaults()
	case "http", "":
		if c.Upstream.HTTP.DialTimeout <= 0 {
			c.Upstream.HTTP.DialTimeout = defaultDial
		}
		if c.Upstream.HTTP.ReadTimeout <= 0 {
			c.Upstream.HTTP.ReadTimeout = defaultRead
		}
	}
}

// Validate 校验必填项。
func (c *Config) Validate() error {
	if c.CacheDir == "" {
		return fmt.Errorf("httpproxy: cache_dir is required")
	}
	if c.MaxSize < 0 {
		return fmt.Errorf("httpproxy: max_size must be non-negative")
	}
	switch c.Upstream.Driver {
	case "", "http", "oss", "cos", "obs", "kodo", "s3", "url", "file", "usb":
		return nil
	default:
		return fmt.Errorf("httpproxy: unknown upstream driver %q (want oss/cos/obs/kodo/s3/url/http)", c.Upstream.Driver)
	}
}

// toFetch 转成驱动配置。
func (c Config) toFetch() fetch.Config {
	return fetch.Config{
		Driver: c.Upstream.Driver,
		OSS:    c.Upstream.OSS,
		COS:    c.Upstream.COS,
		OBS:    c.Upstream.OBS,
		Kodo:   c.Upstream.Kodo,
		S3:     c.Upstream.S3,
		URL:    c.Upstream.URL,
		File:   c.Upstream.File,
		HTTP:   c.Upstream.HTTP,
	}
}

// fillBase 给某个驱动的公共参数填默认值。
func fillBase(b interface {
	SetDefaults()
}, enabled bool) {
	if !enabled {
		return
	}
	b.SetDefaults()
}
