// Package fetch 定义 worker 的上游驱动。
//
// 不依赖任何同工程包；新增存储后端只改这里。
package fetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

// 上游错误分类：worker 据此决定是否重试。
var (
	ErrNotFound  = errors.New("httpproxy: upstream not found")
	ErrForbidden = errors.New("httpproxy: upstream forbidden")
	ErrTransient = errors.New("httpproxy: upstream transient")
)

// Object 是上游对象的一个只读视图。
type Object struct {
	Body    io.ReadCloser
	Size    int64 // 对象总大小；-1 表示未知
	Start   int64 // 实际起点（可能小于请求的 offset）
	ETag    string
	ModTime time.Time
}

// Fetcher 是 worker 的上游驱动。
//
// offset > 0 时尽力返回从 offset 开始的流；不支持 Range 的上游可返回 Start=0，
// worker 会据此清空本地 .part 重下。
type Fetcher interface {
	Open(ctx context.Context, key string, offset int64) (*Object, error)
	Close() error
}

// Rooted 是可选接口：本地目录驱动暴露挂载路径（供文件浏览器）。
type Rooted interface {
	Root() string
}

// Config 是驱动配置。
type Config struct {
	// Driver 为空时等价于 "http"（默认方式：直接 HTTP 源站）。
	Driver string
	OSS    OSSConfig
	COS    COSConfig
	OBS    OBSConfig
	Kodo   KodoConfig
	S3     S3Config
	URL    URLConfig
	File   FileConfig
	HTTP   HTTPConfig
}

// OSSConfig 是阿里云 OSS 驱动配置（worker → 上游，走 TLS）。
type OSSConfig struct {
	Endpoint  string
	Bucket    string
	AccessKey string
	SecretKey string
	Prefix    string

	UseSSL             bool
	InsecureSkipVerify bool
	CAFile             string
	Expires            time.Duration
	DialTimeout        time.Duration
	ReadTimeout        time.Duration
}

// HTTPConfig 是明文 HTTP 源站配置（本地联调 / S3 兼容）。
type HTTPConfig struct {
	Base        string
	DialTimeout time.Duration
	ReadTimeout time.Duration
}

// New 按配置创建驱动；Driver 为空时走默认的 http 驱动。
func New(cfg Config) (Fetcher, error) {
	switch cfg.Driver {
	case "", "http":
		return newHTTP(cfg.HTTP)
	case "oss":
		return newOSS(cfg.OSS)
	case "cos":
		return newCOS(cfg.COS)
	case "obs":
		return newOBS(cfg.OBS)
	case "kodo":
		return newKodo(cfg.Kodo)
	case "s3":
		return newS3(cfg.S3)
	case "url":
		return newURL(cfg.URL)
	case "file", "usb":
		return newFile(cfg.File)
	default:
		return nil, fmt.Errorf("httpproxy: unknown upstream driver %q (want oss/cos/obs/kodo/s3/url/file/http)", cfg.Driver)
	}
}
