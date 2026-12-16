package httpproxy

import (
	"fmt"

	"github.com/lucas-sw/prism/pkg/httpproxy/cos"
	"github.com/lucas-sw/prism/pkg/httpproxy/fileorigin"
	"github.com/lucas-sw/prism/pkg/httpproxy/httporigin"
	"github.com/lucas-sw/prism/pkg/httpproxy/kodo"
	"github.com/lucas-sw/prism/pkg/httpproxy/obs"
	"github.com/lucas-sw/prism/pkg/httpproxy/origin"
	"github.com/lucas-sw/prism/pkg/httpproxy/oss"
	"github.com/lucas-sw/prism/pkg/httpproxy/s3"
	"github.com/lucas-sw/prism/pkg/httpproxy/urlorigin"
)

// Config 是对外的全部配置。
type Config struct {
	// DownloadBaseURL 指定设备访问代理的基础地址，留空时按连接的本机地址选择。
	DownloadBaseURL string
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
	// Addresses 保存 URL 或 OSS 地址，多个源站按路径首段选择。
	Addresses []string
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
type OSS = oss.Config

// HTTPOrigin 是明文 HTTP 源站配置（默认方式）。
type HTTPOrigin = httporigin.Config

// COS 是腾讯云 COS 驱动配置。
type COS = cos.Config

// OBS 是华为云 OBS 驱动配置。
type OBS = obs.Config

// Kodo 是七牛云 Kodo 驱动配置。
type Kodo = kodo.Config

// S3 是 S3 兼容存储驱动配置（AWS / MinIO 等）。
type S3 = s3.Config

// URLOrigin 是「完整 URL 模板」驱动配置（适用于预签名 URL）。
type URLOrigin = urlorigin.Config

// FileOrigin 是本地目录（U 盘 / 挂载盘）驱动配置。
type FileOrigin = fileorigin.Config

// BaseConfig 是各驱动共用的连接与签名参数。
type BaseConfig = origin.BaseConfig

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
		c.Upstream.HTTP.SetDefaults()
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
