package fileproxy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// flight 是一次进行中的回源任务；done 关闭即代表有结果。
type flight struct {
	done chan struct{}
	err  error
}

// ClearCache 清空本地缓存目录。
//
// 刻意跳过「仍有在途下载」的目录：回源正在往 .tmp 里写，
// 把目录整个删掉会让它的 rename 失败，进而把一次正常下载变成 502。
// 跳过比加锁更简单——在途下载结束后，下一次 ClearCache 自然能清干净。
func (p *Proxy) ClearCache() error {
	root := p.cfg.CacheDir
	active, err := activeTmpDirs(root)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			continue
		}
		full := filepath.Join(root, e.Name())
		if e.IsDir() && underAny(full, active) {
			continue
		}
		if err := os.RemoveAll(full); err != nil {
			return err
		}
	}
	return nil
}

// activeTmpDirs 返回含在途 .tmp 的目录集合。
func activeTmpDirs(root string) ([]string, error) {
	var dirs []string
	err := filepath.Walk(root, func(fp string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		if strings.HasSuffix(info.Name(), ".tmp") {
			dirs = append(dirs, filepath.Dir(fp))
		}
		return nil
	})
	return dirs, err
}

// underAny 判断 dir 是否等于或被任一候选目录包含。
func underAny(dir string, candidates []string) bool {
	for _, c := range candidates {
		if dir == c || strings.HasPrefix(dir, c+string(filepath.Separator)) {
			return true
		}
		if strings.HasPrefix(c, dir+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// cacheRelPath 决定缓存 key：默认忽略 OSS 临时签名参数，同一份文件只存一份。
func (p *Proxy) cacheRelPath(cleanRel, rawQuery string) string {
	if !p.cfg.KeepQueryInCacheKey || rawQuery == "" {
		return cleanRel
	}
	sum := sha256.Sum256([]byte(rawQuery))
	return cleanRel + "." + hex.EncodeToString(sum[:6])
}

// fetchWithDedup 保证同一文件并发请求只回源 OSS 一次；
// 回源使用独立于单个客户端的 bgCtx，避免首个客户端断连导致整次下载前功尽弃。
func (p *Proxy) fetchWithDedup(reqCtx context.Context, key, ossRel, rawQuery, dst string) error {
	p.flightMu.Lock()
	if f, ok := p.flights[key]; ok {
		p.flightMu.Unlock()
		select {
		case <-f.done:
			return f.err
		case <-reqCtx.Done():
			return reqCtx.Err()
		}
	}
	f := &flight{done: make(chan struct{})}
	p.flights[key] = f
	p.flightMu.Unlock()

	go func() {
		defer func() {
			close(f.done)
			p.flightMu.Lock()
			delete(p.flights, key)
			p.flightMu.Unlock()
		}()
		// 并发闸门：排队而不是直接拒绝。
		//
		// 用 bgCtx 而不是调用方的 ctx：排队中的文件不该因为首个客户端
		// 断连而放弃——它一旦开始下载，结果对所有等待者都有用。
		p.pending.Add(1)
		defer p.pending.Add(-1)
		select {
		case p.sem <- struct{}{}:
			defer func() { <-p.sem }()
		case <-p.bgCtx.Done():
			f.err = context.Canceled
			return
		}
		f.err = p.downloadFromOSS(ossRel, rawQuery, dst)
	}()

	select {
	case <-f.done:
		return f.err
	case <-reqCtx.Done():
		return reqCtx.Err()
	}
}

// downloadFromOSS 回源下载并原子落盘。
func (p *Proxy) downloadFromOSS(ossRel, rawQuery, dst string) error {
	base := p.getOSS()
	if base == "" {
		return errors.New("oss base url not configured")
	}

	upstream := base + "/" + ossRel
	if rawQuery != "" {
		upstream += "?" + rawQuery
	}

	dlCtx, cancel := context.WithTimeout(p.bgCtx, p.cfg.DownloadTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, upstream, nil)
	if err != nil {
		return err
	}
	// AK/SK 签名（未配置时不加任何头）。
	p.signer.sign(req)
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return &UpstreamError{Status: resp.StatusCode, Op: "fetch " + ossRel}
	}

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+"-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(tmp, resp.Body); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	cleanup = false

	// 淘汰时保护刚写完的这份文件：缓存上限小于单个文件时，
	// 否则会出现「刚下完就被自己删掉」，下一次请求又得回源，缓存完全失效。
	go p.evictIfNeeded(dst)
	return nil
}

// evictGrace 是「刚被写入或刚被读取」的文件保护窗口。
//
// 读取会刷新 mtime（见 serveLocalFile），因此这个窗口同时保护了
// 正在被反复下载的文件，避免一段时间内被淘汰后立刻又被回源。
const evictGrace = 30 * time.Second

// evictIfNeeded 按最久未访问淘汰，直到总大小回到上限以内。
//
// keep 是刚写完的路径，任何情况下都不删；宽限期内的文件也不删。
// 这两条保证「缓存上限小于单个文件」时不会出现自我淘汰的死循环。
func (p *Proxy) evictIfNeeded(keep string) {
	p.evictMu.Lock()
	defer p.evictMu.Unlock()

	maxBytes := p.cfg.MaxSizeMB << 20
	type item struct {
		path    string
		size    int64
		modTime time.Time
	}
	var (
		items []item
		total int64
		now   = time.Now()
	)
	_ = filepath.Walk(p.cfg.CacheDir, func(fp string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || strings.HasSuffix(fp, ".tmp") {
			return nil
		}
		items = append(items, item{path: fp, size: info.Size(), modTime: info.ModTime()})
		total += info.Size()
		return nil
	})
	if total <= maxBytes {
		return
	}

	// 按最久未访问（mtime）顺序淘汰
	sort.Slice(items, func(i, j int) bool { return items[i].modTime.Before(items[j].modTime) })
	for _, it := range items {
		if total <= maxBytes {
			break
		}
		if keep != "" && it.path == keep {
			continue
		}
		if now.Sub(it.modTime) < evictGrace {
			continue
		}
		if os.Remove(it.path) == nil {
			total -= it.size
		}
	}
}

// serveLocalFile 用 http.ServeContent 提供文件：自带 Range / HEAD / 条件请求。
// cacheStatus 非空时写入 X-Cache-Status；touch 用于刷新 mtime 供 LRU 参考。
func serveLocalFile(w http.ResponseWriter, r *http.Request, filePath, cacheStatus string, touch bool) bool {
	f, err := os.Open(filePath)
	if err != nil {
		return false
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return false
	}
	if touch {
		now := time.Now()
		_ = os.Chtimes(filePath, now, now)
	}
	if cacheStatus != "" {
		w.Header().Set("X-Cache-Status", cacheStatus)
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
	return true
}

// safeJoin 把请求相对路径拼到 root 下，并确保结果不逃出 root。
func safeJoin(root, rel string) (string, error) {
	if strings.ContainsRune(rel, '\x00') {
		return "", errors.New("null byte in path")
	}
	clean := strings.TrimPrefix(path.Clean("/"+rel), "/")
	if clean == "" || clean == "." {
		return "", errors.New("empty path")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	target := filepath.Join(absRoot, filepath.FromSlash(clean))
	r, err := filepath.Rel(absRoot, target)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", errors.New("path escapes root")
	}
	return target, nil
}

// statDir 统计目录下的文件数与非 .tmp 总字节数。
func statDir(root string) (count int, totalBytes int64) {
	if root == "" {
		return 0, 0
	}
	_ = filepath.Walk(root, func(fp string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || strings.HasSuffix(fp, ".tmp") {
			return nil
		}
		count++
		totalBytes += info.Size()
		return nil
	})
	return count, totalBytes
}
