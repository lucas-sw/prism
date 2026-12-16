// Package httpproxy 是一个轻量边缘文件代理：
//
//   - worker 从上游（OSS / HTTP）下载到 .part，客户端可同时读取；
//   - 同一 key 只回源一次，失败重试 3 次后所有客户端一起失败；
//   - 客户端侧是纯 HTTP，无 TLS 配置；TLS 只用于 worker → 上游。
//
// 最小用法：
//
//	p, err := httpproxy.New(httpproxy.Config{
//	    CacheDir: "/data/fw",
//	    MaxSize:  50 << 30,
//	    Upstream: httpproxy.Upstream{
//	        Driver: "oss",
//	        OSS: httpproxy.OSS{Endpoint: "...", Bucket: "...", AccessKey: "...", SecretKey: "..."},
//	    },
//	})
//	if err != nil { log.Fatal(err) }
//	http.Handle("/f/", p.Handler())
//	log.Fatal(http.ListenAndServe(":18080", nil))
package httpproxy

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/lucas-sw/prism/pkg/httpproxy/contract"
	"github.com/lucas-sw/prism/pkg/httpproxy/cos"
	"github.com/lucas-sw/prism/pkg/httpproxy/fileorigin"
	"github.com/lucas-sw/prism/pkg/httpproxy/httporigin"
	"github.com/lucas-sw/prism/pkg/httpproxy/internal/bus"
	"github.com/lucas-sw/prism/pkg/httpproxy/internal/observe"
	"github.com/lucas-sw/prism/pkg/httpproxy/internal/store"
	"github.com/lucas-sw/prism/pkg/httpproxy/kodo"
	"github.com/lucas-sw/prism/pkg/httpproxy/obs"
	"github.com/lucas-sw/prism/pkg/httpproxy/oss"
	"github.com/lucas-sw/prism/pkg/httpproxy/s3"
	"github.com/lucas-sw/prism/pkg/httpproxy/server"
	"github.com/lucas-sw/prism/pkg/httpproxy/urlorigin"
)

// Stats 是运行统计快照。
type Stats struct {
	Requests  int64
	Fetches   int64 // 回源次数：N 个请求共用 1 次回源时，这里就是 1
	Failed    int64
	BytesSent int64
}

// Proxy 是边缘文件代理实例。
type Proxy struct {
	cfg    Config
	srv    *http.Server
	addr   string
	disk   contract.Store
	f      contract.Fetcher
	mgr    *bus.Manager
	obs    contract.Observer
	ctr    *observe.Counter
	cancel context.CancelFunc
}

// New 创建代理（不监听端口）。
func New(cfg Config) (*Proxy, error) {
	cfg.withDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	disk, err := store.New(cfg.CacheDir)
	if err != nil {
		return nil, err
	}
	f, err := newFetcher(cfg.Upstream)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	var obs contract.Observer = contract.Noop{}
	switch {
	case cfg.Observer != nil:
		obs = cfg.Observer
	case cfg.Log:
		obs = newLogObserver("httpproxy")
	}
	ctr := &observe.Counter{}
	p := &Proxy{cfg: cfg, disk: disk, f: f, obs: obs, ctr: ctr, cancel: cancel}
	p.mgr = bus.New(ctx, disk, f, obs, ctr)
	return p, nil
}

// newFetcher 按配置选择上游驱动。
func newFetcher(u Upstream) (contract.Fetcher, error) {
	if u.Addresses != nil {
		f := &sources{cfg: u}
		if err := f.set(u.Addresses); err != nil {
			return nil, err
		}
		return f, nil
	}
	switch u.Driver {
	case "oss":
		return oss.New(u.OSS)
	case "cos":
		return cos.New(u.COS)
	case "obs":
		return obs.New(u.OBS)
	case "kodo":
		return kodo.New(u.Kodo)
	case "s3":
		return s3.New(u.S3)
	case "url":
		return urlorigin.New(u.URL)
	case "file", "usb":
		return fileorigin.New(u.File)
	case "http", "":
		return httporigin.New(u.HTTP)
	default:
		return nil, fmt.Errorf("httpproxy: unknown upstream driver %q", u.Driver)
	}
}

// SetOrigins 原子替换地址切片，保留原驱动和签名配置，不重启监听器。
func (p *Proxy) SetOrigins(addresses []string) error {
	f, ok := p.f.(*sources)
	if !ok {
		return fmt.Errorf("httpproxy: upstream does not use addresses")
	}
	return f.set(addresses)
}

// Handler 返回 http.Handler（路由 /f/<key>）。
func (p *Proxy) Handler() http.Handler {
	h := &server.Handler{Bus: p.mgr, Obs: p.obs, Ctr: p.ctr}
	if f, ok := p.f.(*sources); ok {
		h.CacheKey = f.CacheKey
	}
	if p.cfg.WebProxy {
		h.Web = &server.WebProxy{AllowPrivate: p.cfg.AllowPrivateTargets}
	}
	if p.cfg.WebUI {
		fb := &server.FileBrowser{}
		if rooted, ok := p.f.(contract.Rooted); ok {
			fb.USB = rooted.Root()
		}
		fb.Cached = func() ([]server.FileEntry, error) {
			metas, err := p.disk.List()
			if err != nil {
				return nil, err
			}
			out := make([]server.FileEntry, 0, len(metas))
			for _, m := range metas {
				key := m.Key
				if h.CacheKey != nil {
					_, key, _ = strings.Cut(m.Key, "\x00")
					if current, ok := h.CacheKey(key); !ok || current != m.Key {
						continue
					}
				}
				out = append(out, server.FileEntry{Key: key, Size: m.Size, MTime: m.MTime})
			}
			return out, nil
		}
		h.Files = fb
	}
	if p.cfg.WebUI && p.cfg.UploadDir != "" && p.cfg.UploadToken != "" {
		h.Uploader = &server.Uploader{
			Dir: p.cfg.UploadDir, Token: p.cfg.UploadToken, MaxBytes: p.cfg.MaxUploadBytes,
		}
	}
	return h
}

// Stats 返回累计统计。
func (p *Proxy) Stats() Stats {
	return Stats{
		Requests:  p.ctr.Requests.Load(),
		Fetches:   p.ctr.Fetches.Load(),
		Failed:    p.ctr.Failed.Load(),
		BytesSent: p.ctr.Bytes.Load(),
	}
}

// Close 取消在途 Worker、释放连接，并按上限清理缓存。
func (p *Proxy) Close() error {
	p.cancel()
	if p.srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = p.srv.Shutdown(ctx)
		cancel()
	}
	_ = p.f.Close()
	_, _ = p.disk.Sweep(p.cfg.MaxSize)
	return nil
}
