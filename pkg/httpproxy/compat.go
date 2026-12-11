package httpproxy

import (
	"net/http"
	"net/url"
	"strings"
	"time"
)

// LegacyConfig 是旧版生成器使用的配置形态，保留以兼容已生成的工程。
//
// 新代码请直接用 Config + New；LegacyConfig 只做字段映射：
//   - OSSBase  → url 驱动模板 "<OSSBase>/{key}"
//   - MaxSizeMB → MaxSize
//   - Addr     → 由 Start 启动的 http.Server 监听地址
//
// USB、自签名 OSS（OSSSign/AK/SK）在新引擎里不再支持。
type LegacyConfig struct {
	Addr            string
	SelfAddr        string
	OSSBase         string
	USBDir          string
	CacheDir        string
	MaxSizeMB       int64
	MaxConcurrent   int
	DownloadTimeout time.Duration

	OSSAK, OSSSK, OSSRegion                  string
	OSSSign                                  string
	OSSTLSCA, OSSTLSClientCert, OSSClientKey string

	// Observer 可选：把代理运行事件接到调用方的日志 / 指标。
	Observer Observer
}

// Start 兼容旧生成器：按 LegacyConfig 创建代理并监听端口。
func Start(cfg LegacyConfig) (*Proxy, error) {
	up := Upstream{Driver: "url", URL: URLOrigin{Template: strings.TrimRight(cfg.OSSBase, "/") + "/{key}"}}
	if cfg.USBDir != "" {
		up = Upstream{Driver: "file", File: FileOrigin{Root: cfg.USBDir}}
	}
	p, err := New(Config{
		CacheDir: cfg.CacheDir,
		MaxSize:  cfg.MaxSizeMB << 20,
		Upstream: up,
		Observer: cfg.Observer,
	})
	if err != nil {
		return nil, err
	}
	addr := cfg.Addr
	if addr == "" {
		addr = ":8080"
	}
	srv := &http.Server{Addr: addr, Handler: p.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.ListenAndServe() }()
	p.srv = srv
	p.addr = addr
	return p, nil
}

// Addr 返回监听地址（兼容旧接口）。
func (p *Proxy) Addr() string { return p.addr }

// BaseURL 返回本机访问自己的基础地址（兼容旧接口）。
func (p *Proxy) BaseURL() string {
	host := p.addr
	if strings.HasPrefix(host, ":") {
		host = "127.0.0.1" + host
	}
	if strings.HasPrefix(host, "0.0.0.0") {
		host = strings.Replace(host, "0.0.0.0", "127.0.0.1", 1)
	}
	return "http://" + host
}

// OSSURL 返回文件的下载地址（兼容旧接口）。
func (p *Proxy) OSSURL(rel string) string {
	return p.BaseURL() + "/f/" + url.PathEscape(strings.TrimLeft(rel, "/"))
}

// USBURL 保留签名；新引擎不支持 U 盘直读。
func (p *Proxy) USBURL(rel string) string { return p.OSSURL(rel) }
