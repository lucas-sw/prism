package httpproxy

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync/atomic"

	"github.com/lucas-sw/prism/pkg/httpproxy/contract"
	"github.com/lucas-sw/prism/pkg/httpproxy/origin"
	"github.com/lucas-sw/prism/pkg/httpproxy/oss"
	"github.com/lucas-sw/prism/pkg/httpproxy/urlorigin"
)

// sources 统一处理单地址和带前缀的多地址，每次更新整表替换。
type sources struct {
	cfg  Upstream
	list atomic.Pointer[[]source]
}

type source struct {
	base  origin.Address
	id    string
	fetch contract.Fetcher
}

// set 先装配全部驱动，失败时保留原来的地址和连接。
func (s *sources) set(values []string) error {
	if s.cfg.Driver != "url" && s.cfg.Driver != "oss" {
		return fmt.Errorf("httpproxy: addresses require url or oss driver")
	}
	bases, err := origin.ParseAddresses(values, s.cfg.Driver == "oss")
	if err != nil {
		return err
	}
	list := make([]source, 0, len(bases))
	for _, base := range bases {
		var f contract.Fetcher
		if s.cfg.Driver == "oss" {
			cfg := s.cfg.OSS
			cfg.Bucket, cfg.Endpoint, _ = strings.Cut(base.Host, ".")
			f, err = oss.New(cfg)
		} else {
			cfg := s.cfg.URL
			cfg.Template = base.String() + "/{key}"
			f, err = urlorigin.New(cfg)
		}
		if err != nil {
			for _, src := range list {
				_ = src.fetch.Close()
			}
			return err
		}
		list = append(list, source{base: base, id: origin.SHA256Hex(base.Prefix + "\x00" + base.String()), fetch: f})
	}
	if old := s.list.Swap(&list); old != nil {
		for _, src := range *old {
			_ = src.fetch.Close()
		}
	}
	return nil
}

// ProxyURL 将已配置源站的对象地址转换为设备可访问的下载地址。
// local 是该设备连接的本机端点。未命中、带查询参数或无法确定下载地址时保留原值。
func (p *Proxy) ProxyURL(raw string, local net.Addr) string {
	if p == nil {
		return raw
	}
	s, ok := p.f.(*sources)
	if !ok {
		return raw
	}
	list := s.list.Load()
	if list == nil {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return raw
	}
	if strings.Contains(u.Path, "..") || strings.ContainsAny(u.Path, "\x00\\") || strings.HasSuffix(u.Path, "/") {
		return raw
	}

	// 同一域名可挂载多个目录，按完整目录边界取最长匹配。
	key := ""
	matched := -1
	for i := range *list {
		base := &(*list)[i].base
		if u.Scheme != base.Scheme || !strings.EqualFold(u.Host, base.Host) || len(base.Path) <= matched {
			continue
		}
		path, ok := strings.CutPrefix(u.Path, base.Path+"/")
		if !ok || path == "" || strings.HasPrefix(path, "/") {
			continue
		}
		matched = len(base.Path)
		key = path
		if base.Prefix != "" {
			key = base.Prefix + "/" + path
		}
	}
	if key == "" {
		return raw
	}

	baseURL := p.cfg.DownloadBaseURL
	if baseURL == "" {
		host, port, err := net.SplitHostPort(p.addr)
		if err != nil {
			return raw
		}
		if host == "" || net.ParseIP(host).IsUnspecified() {
			if local == nil {
				return raw
			}
			host, _, err = net.SplitHostPort(local.String())
			if err != nil || host == "" || net.ParseIP(host).IsUnspecified() {
				return raw
			}
		}
		baseURL = "http://" + net.JoinHostPort(host, port)
	}
	dst, err := url.Parse(baseURL)
	if err != nil || (dst.Scheme != "http" && dst.Scheme != "https") || dst.Hostname() == "" || dst.User != nil || dst.RawQuery != "" || dst.Fragment != "" || net.ParseIP(dst.Hostname()).IsUnspecified() {
		return raw
	}
	root := strings.TrimRight(dst.Path, "/") + "/f/"
	if dst.Scheme == u.Scheme && strings.EqualFold(dst.Host, u.Host) && strings.HasPrefix(u.Path, root) {
		return raw
	}
	dst.Path = root + key
	dst.RawPath = ""
	return dst.String()
}

// match 只去掉匹配的第一段，单地址没有前缀时保留完整对象路径。
func (s *sources) match(key string) (*source, string) {
	list := s.list.Load()
	if list == nil || key == "" || strings.HasPrefix(key, "/") || strings.ContainsAny(key, "\x00\\") {
		return nil, ""
	}
	prefix, path, _ := strings.Cut(key, "/")
	for i := range *list {
		src := &(*list)[i]
		if src.base.Prefix == "" {
			return src, key
		}
		if prefix == src.base.Prefix && path != "" && !strings.HasPrefix(path, "/") {
			return src, path
		}
	}
	return nil, ""
}

// CacheKey 在读缓存前检查映射，地址改变时同名对象和断点不会混用。
func (s *sources) CacheKey(key string) (string, bool) {
	src, _ := s.match(key)
	if src == nil {
		return "", false
	}
	return src.id + "\x00" + key, true
}

// Open 重新核对源站，禁止把切换后的数据写入旧缓存。
func (s *sources) Open(ctx context.Context, key string, offset int64) (*contract.Object, error) {
	id, raw, _ := strings.Cut(key, "\x00")
	src, path := s.match(raw)
	if src == nil || src.id != id {
		return nil, contract.ErrNotFound
	}
	u := src.base.URL
	u.Path += "/" + path
	if plain, ok := src.fetch.(*urlorigin.Fetcher); ok {
		return plain.OpenURL(ctx, u.String(), offset)
	}
	return src.fetch.Open(ctx, strings.TrimPrefix(u.EscapedPath(), "/"), offset)
}

// Close 释放所有源站的空闲连接。
func (s *sources) Close() error {
	if list := s.list.Swap(nil); list != nil {
		for _, src := range *list {
			_ = src.fetch.Close()
		}
	}
	return nil
}
