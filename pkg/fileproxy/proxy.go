// Package fileproxy 提供 OTA 文件代理：本地缓存 + 回源 OSS + U 盘直读。
//
// 设计约束：
//   - 只依赖标准库，不起后台常驻协程；生命周期由 Start/Close 显式掌握；
//   - 缓存以「请求路径」为 key，OSS 临时签名参数默认不参与（可配 KeepQueryInCacheKey）；
//   - 同一文件的并发回源只打一次上游（singleflight），首个客户端断连不影响下载；
//   - 落盘走「同目录 .tmp + rename」，读者永远看不到半截文件；
//   - 路径一律经 safeJoin 归一化，拒绝 .. 与空字节，杜绝目录穿越。
//
// 典型接法：
//
//	fp, err := fileproxy.Start(cfg.FileProxy)
//	if err != nil {
//		return err
//	}
//	defer fp.Close(context.Background())
//
//	// 运行时热切换源站
//	fp.SetOSS("https://new-bucket.oss-cn-hangzhou.aliyuncs.com")
//	fp.Status()  // 命中率、缓存体积、U 盘文件数
package fileproxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Config 是 fileproxy 基础设施的启动配置（可直接映射 Prism 的 yaml/json 配置段）。
type Config struct {
	Addr                string            `yaml:"addr" json:"addr"`                                       // 监听地址，默认 ":8080"
	OSSBase             string            `yaml:"oss_base" json:"oss_base"`                               // 云端 OSS 基础地址
	USBDir              string            `yaml:"usb_dir" json:"usb_dir"`                                 // U 盘挂载目录，如 "/mnt/usb/ota"
	CacheDir            string            `yaml:"cache_dir" json:"cache_dir"`                             // 本地缓存目录，默认 "/opssota/file_cache"
	MaxSizeMB           int64             `yaml:"max_size_mb" json:"max_size_mb"`                         // 缓存上限(MB)，默认 4096
	DownloadTimeout     time.Duration     `yaml:"download_timeout" json:"download_timeout"`               // 单次 OSS 回源超时，默认 10m
	KeepQueryInCacheKey bool              `yaml:"keep_query_in_cache_key" json:"keep_query_in_cache_key"` // 默认 false：忽略 OSS 临时签名参数，复用同一份缓存
	Routes              map[string]string `yaml:"routes" json:"routes"`                                   // 可选本地反向代理，如 {"/api/": "http://127.0.0.1:9000"}

	// SelfAddr 是「本机访问自己」的基础地址（含 scheme 更直观，如 http://192.168.1.10:8080）。
	// 为空时由 Addr 推导：监听在 0.0.0.0 或 : 时回落 127.0.0.1。
	SelfAddr string `yaml:"self_addr" json:"self_addr"`

	// OSS 鉴权：AK/SK 只存内存，不落盘、不打日志。
	OSSAK     string   `yaml:"oss_ak" json:"-"`
	OSSSK     string   `yaml:"oss_sk" json:"-"`
	OSSSign   SignMode `yaml:"oss_sign" json:"oss_sign"`     // v1（阿里云）/ v4（S3 兼容）/ 空=不签名
	OSSRegion string   `yaml:"oss_region" json:"oss_region"` // v4 必填可空（默认 us-east-1）

	// TLS 材料：直接给 PEM 内容，不读 certs 目录。
	OSSTLSCA         string `yaml:"oss_tls_ca" json:"-"`
	OSSTLSClientCert string `yaml:"oss_tls_cert" json:"-"`
	OSSTLSClientKey  string `yaml:"oss_tls_key" json:"-"`
}

// USBFile 是 U 盘里一个可下载文件的描述。
type USBFile struct {
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
	URL     string    `json:"url"`
}

// Status 是运行时状态与缓存统计的快照。
type Status struct {
	Addr       string  `json:"addr"`
	OSSBase    string  `json:"oss_base"`
	USBDir     string  `json:"usb_dir"`
	CacheDir   string  `json:"cache_dir"`
	MaxSizeMB  int64   `json:"max_size_mb"`
	CacheBytes int64   `json:"cache_bytes"`
	CacheCount int     `json:"cache_count"`
	USBCount   int     `json:"usb_count"`
	Hits       int64   `json:"hits"`
	Misses     int64   `json:"misses"`
	HitRate    float64 `json:"hit_rate"`
}

// Proxy 是一个已启动的文件代理实例。
type Proxy struct {
	cfg      Config
	ln       net.Listener
	server   *http.Server
	client   *http.Client
	bgCtx    context.Context
	bgCancel context.CancelFunc

	ossMu   sync.RWMutex
	ossBase string

	flightMu sync.Mutex
	flights  map[string]*flight
	evictMu  sync.Mutex

	hits   atomic.Int64
	misses atomic.Int64

	// signer 给 OSS 请求签名（AK/SK 只在内存）。
	signer signer
}

// Start 启动代理下载服务（同步监听端口，端口冲突立即返回 error）。
func Start(cfg Config) (*Proxy, error) {
	if cfg.Addr == "" {
		cfg.Addr = ":8080"
	}
	if cfg.CacheDir == "" {
		cfg.CacheDir = "/opssota/file_cache"
	}
	if cfg.MaxSizeMB <= 0 {
		cfg.MaxSizeMB = 4096
	}
	if cfg.DownloadTimeout <= 0 {
		cfg.DownloadTimeout = 10 * time.Minute
	}
	if err := os.MkdirAll(cfg.CacheDir, 0o755); err != nil {
		return nil, fmt.Errorf("fileproxy: create cache dir: %w", err)
	}

	// TLS 材料只在这里用一次：构造 Transport 后不再保留 PEM。
	tlsCfg, err := tlsConfig(cfg.OSSTLSCA, cfg.OSSTLSClientCert, cfg.OSSTLSClientKey)
	if err != nil {
		return nil, err
	}

	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return nil, fmt.Errorf("fileproxy: listen %s: %w", cfg.Addr, err)
	}

	bgCtx, bgCancel := context.WithCancel(context.Background())
	p := &Proxy{
		cfg:      cfg,
		ln:       ln,
		bgCtx:    bgCtx,
		bgCancel: bgCancel,
		ossBase:  strings.TrimRight(strings.TrimSpace(cfg.OSSBase), "/"),
		client:   &http.Client{Transport: newTransport(tlsCfg), Timeout: 0}, // 超时由单次请求 context 控制
		signer:   signer{ak: cfg.OSSAK, sk: cfg.OSSSK, mode: cfg.OSSSign, region: cfg.OSSRegion},
		flights:  make(map[string]*flight),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/health", p.handleHealth)
	mux.HandleFunc("/status", p.handleStatus)
	mux.HandleFunc("/api/usb", p.handleListUSB)
	mux.HandleFunc("/oss/", p.handleOSS)
	mux.HandleFunc("/usb/", p.handleUSB)

	// 可选：挂载本地反向代理路由
	for prefix, target := range cfg.Routes {
		if err := mountReverseProxy(mux, prefix, target); err != nil {
			_ = ln.Close()
			bgCancel()
			return nil, err
		}
	}

	p.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		if err := p.server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			// 框架层可按需接入 Prism logger
			_, _ = fmt.Fprintf(os.Stderr, "fileproxy serve error: %v\n", err)
		}
	}()
	return p, nil
}

// BaseURL 返回「本机访问自己」的基础地址，如 http://127.0.0.1:8080。
//
// 优先级：SelfAddr > 监听地址推导。监听在 0.0.0.0 / : 时回落 127.0.0.1，
// 否则用实际监听地址（如 192.168.1.10:8080），供 OTA 拼下载 URL。
func (p *Proxy) BaseURL() string {
	if s := strings.TrimSpace(p.cfg.SelfAddr); s != "" {
		if strings.Contains(s, "://") {
			return strings.TrimRight(s, "/")
		}
		return "http://" + strings.TrimRight(s, "/")
	}
	host, port, err := net.SplitHostPort(p.Addr())
	if err != nil {
		return "http://" + p.Addr()
	}
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// Addr 返回实际监听地址（测试传 ":0" 时很有用）。
func (p *Proxy) Addr() string {
	return p.ln.Addr().String()
}

// Close 优雅关闭：停止接收新请求、取消进行中的后台 OSS 下载、等待活跃连接退出。
func (p *Proxy) Close(ctx context.Context) error {
	p.bgCancel()
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
	}
	p.client.CloseIdleConnections()
	return p.server.Shutdown(ctx)
}

// SetOSS 运行时热切换云端 OSS 地址，无需重启服务。
func (p *Proxy) SetOSS(ossBase string) {
	p.ossMu.Lock()
	p.ossBase = strings.TrimRight(strings.TrimSpace(ossBase), "/")
	p.ossMu.Unlock()
}

func (p *Proxy) getOSS() string {
	p.ossMu.RLock()
	defer p.ossMu.RUnlock()
	return p.ossBase
}

// Status 返回运行时状态与缓存统计。
func (p *Proxy) Status() Status {
	cacheCount, cacheBytes := statDir(p.cfg.CacheDir)
	usbFiles := p.ListUSB()
	hits := p.hits.Load()
	misses := p.misses.Load()
	var rate float64
	if total := hits + misses; total > 0 {
		rate = float64(hits) / float64(total)
	}
	return Status{
		Addr:       p.Addr(),
		OSSBase:    p.getOSS(),
		USBDir:     p.cfg.USBDir,
		CacheDir:   p.cfg.CacheDir,
		MaxSizeMB:  p.cfg.MaxSizeMB,
		CacheBytes: cacheBytes,
		CacheCount: cacheCount,
		USBCount:   len(usbFiles),
		Hits:       hits,
		Misses:     misses,
		HitRate:    rate,
	}
}

// ListUSB 查询 U 盘内可供下载的文件列表（目录不存在或未挂载时返回空切片）。
func (p *Proxy) ListUSB() []USBFile {
	if p.cfg.USBDir == "" {
		return nil
	}
	info, err := os.Stat(p.cfg.USBDir)
	if err != nil || !info.IsDir() {
		return nil
	}
	var list []USBFile
	_ = filepath.Walk(p.cfg.USBDir, func(fp string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() || strings.HasPrefix(fi.Name(), ".") {
			return nil
		}
		rel, err := filepath.Rel(p.cfg.USBDir, fp)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		list = append(list, USBFile{
			Name:    rel,
			Size:    fi.Size(),
			ModTime: fi.ModTime(),
			URL:     "/usb/" + rel,
		})
		return nil
	})
	return list
}

// ==================== HTTP Handlers ====================

func (p *Proxy) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (p *Proxy) handleStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, p.Status())
}

func (p *Proxy) handleListUSB(w http.ResponseWriter, _ *http.Request) {
	files := p.ListUSB()
	if files == nil {
		files = []USBFile{}
	}
	writeJSON(w, http.StatusOK, files)
}

func (p *Proxy) handleUSB(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if p.cfg.USBDir == "" {
		http.Error(w, "usb download disabled", http.StatusNotFound)
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, "/usb/")
	localPath, err := safeJoin(p.cfg.USBDir, rel)
	if err != nil {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	w.Header().Set("X-OTA-Source", "usb")
	if !serveLocalFile(w, r, localPath, "", false) {
		http.NotFound(w, r)
	}
}

func (p *Proxy) handleOSS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	rawRel := strings.TrimPrefix(r.URL.Path, "/oss/")
	cleanRel := strings.TrimPrefix(path.Clean("/"+rawRel), "/")
	if cleanRel == "" || cleanRel == "." || strings.HasPrefix(cleanRel, "..") {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}

	cacheRel := p.cacheRelPath(cleanRel, r.URL.RawQuery)
	localPath, err := safeJoin(p.cfg.CacheDir, cacheRel)
	if err != nil {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}

	w.Header().Set("X-OTA-Source", "oss")

	// 1. 命中本地缓存
	if serveLocalFile(w, r, localPath, "HIT", true) {
		p.hits.Add(1)
		return
	}

	// 2. 未命中：防并发击穿回源 OSS
	p.misses.Add(1)
	if err := p.fetchWithDedup(r.Context(), cacheRel, cleanRel, r.URL.RawQuery, localPath); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			http.Error(w, "request timeout or canceled", http.StatusGatewayTimeout)
			return
		}
		http.Error(w, "oss fetch failed: "+err.Error(), http.StatusBadGateway)
		return
	}

	if !serveLocalFile(w, r, localPath, "MISS", true) {
		http.Error(w, "cached file unavailable", http.StatusInternalServerError)
	}
}

func mountReverseProxy(mux *http.ServeMux, prefix, target string) error {
	if !strings.HasPrefix(prefix, "/") {
		return fmt.Errorf("fileproxy: route prefix %q must start with /", prefix)
	}
	u, err := url.Parse(target)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("fileproxy: invalid route target %q", target)
	}
	rp := httputil.NewSingleHostReverseProxy(u)
	mux.Handle(prefix, rp)
	return nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
