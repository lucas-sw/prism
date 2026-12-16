package httpproxy

import (
	"net"
	"net/http"
	"strings"
	"time"
)

// Start 创建代理并监听 addr。
//
// 这是给「随服务启动」场景的便捷入口；需要自己管理 http.Server 时用 New + Handler。
func Start(cfg Config, addr string) (*Proxy, error) {
	if addr == "" {
		addr = ":8080"
	}
	p, err := New(cfg)
	if err != nil {
		return nil, err
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           p.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		_ = p.Close()
		return nil, err
	}
	p.srv = srv
	p.addr = addr
	if host, port, err := net.SplitHostPort(addr); err == nil && port == "0" {
		_, actual, _ := net.SplitHostPort(ln.Addr().String())
		p.addr = net.JoinHostPort(host, actual)
	}
	go func() { _ = srv.Serve(ln) }()
	return p, nil
}

// Addr 返回监听地址。
func (p *Proxy) Addr() string { return p.addr }

// BaseURL 返回显式下载地址，未配置时返回本机访问地址。
func (p *Proxy) BaseURL() string {
	if p.cfg.DownloadBaseURL != "" {
		return strings.TrimRight(p.cfg.DownloadBaseURL, "/")
	}
	host := strings.TrimSpace(p.addr)
	if strings.HasPrefix(host, ":") {
		host = "127.0.0.1" + host
	}
	if strings.HasPrefix(host, "0.0.0.0") {
		host = strings.Replace(host, "0.0.0.0", "127.0.0.1", 1)
	}
	if host == "" {
		host = "127.0.0.1:8080"
	}
	return "http://" + host
}
