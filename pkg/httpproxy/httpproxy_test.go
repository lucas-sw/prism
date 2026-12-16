package httpproxy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lucas-sw/prism/pkg/httpproxy/contract"
	"github.com/lucas-sw/prism/pkg/httpproxy/internal/worker"
)

// rangeOf 是测试用的最小 Range 解析（只支持 bytes=N- 与 bytes=a-b）。
func rangeOf(h string, size int64) (int64, int64, bool) {
	spec := strings.TrimPrefix(h, "bytes=")
	a, b, ok := strings.Cut(spec, "-")
	if !ok {
		return 0, 0, false
	}
	start, err := strconv.ParseInt(a, 10, 64)
	if err != nil || start < 0 || start >= size {
		return 0, 0, false
	}
	end := size - 1
	if b != "" {
		e, err := strconv.ParseInt(b, 10, 64)
		if err != nil || e < start {
			return 0, 0, false
		}
		if e < end {
			end = e
		}
	}
	return start, end, true
}

// slowOrigin 是支持 Range 的慢速源站；failFirst 为前 N 次失败。
func slowOrigin(data []byte, delay time.Duration, failFirst *atomic.Int32, hits *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if failFirst != nil && n <= failFirst.Load() {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		start, end := int64(0), int64(len(data))-1
		status := http.StatusOK
		if rh := r.Header.Get("Range"); rh != "" {
			s, e, ok := rangeOf(rh, int64(len(data)))
			if !ok {
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			start, end, status = s, e, http.StatusPartialContent
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
		}
		w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
		w.Header().Set("ETag", `"v1"`)
		w.WriteHeader(status)
		const chunk = 16 << 10
		for off := start; off <= end; off += chunk {
			m := int64(chunk)
			if off+m > end+1 {
				m = end + 1 - off
			}
			if _, err := w.Write(data[off : off+m]); err != nil {
				return
			}
			_ = http.NewResponseController(w).Flush()
			time.Sleep(delay)
		}
	}
}

func newTestProxy(t *testing.T, originURL string) (*Proxy, *httptest.Server) {
	t.Helper()
	worker.BackoffFn = func(int) time.Duration { return time.Millisecond }
	p, err := New(Config{
		CacheDir: t.TempDir(),
		Upstream: Upstream{Driver: "http", HTTP: HTTPOrigin{Base: originURL}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(p.Handler())
	t.Cleanup(func() { ts.Close(); _ = p.Close() })
	return p, ts
}

// TestStreamWhileDownloading：1 号下载时，2 号用 Range 同时读尾部；只回源一次。
func TestStreamWhileDownloading(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789abcdef"), 1<<16)
	var hits, noFail atomic.Int32
	origin := httptest.NewServer(slowOrigin(data, 2*time.Millisecond, &noFail, &hits))
	defer origin.Close()
	_, ts := newTestProxy(t, origin.URL)

	done := make(chan []byte, 1)
	go func() {
		resp, err := http.Get(ts.URL + "/f/big.bin")
		if err != nil {
			done <- nil
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		done <- b
	}()

	time.Sleep(30 * time.Millisecond)

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/f/big.bin", nil)
	const from = int64(700 << 10)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-", from))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("status=%d, want 206", resp.StatusCode)
	}
	part, _ := io.ReadAll(resp.Body)
	if !bytes.Equal(part, data[from:]) {
		t.Fatalf("Range 内容不一致：%d bytes", len(part))
	}

	body := <-done
	if !bytes.Equal(body, data) || sha256.Sum256(body) != sha256.Sum256(data) {
		t.Fatalf("完整下载不一致：%d bytes", len(body))
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("回源次数=%d, want 1", n)
	}
}

// TestRetryThenSuccess：前两次 500，第三次成功。
func TestRetryThenSuccess(t *testing.T) {
	data := []byte("firmware-payload")
	var hits, fail atomic.Int32
	fail.Store(2)
	origin := httptest.NewServer(slowOrigin(data, 0, &fail, &hits))
	defer origin.Close()
	_, ts := newTestProxy(t, origin.URL)

	resp, err := http.Get(ts.URL + "/f/fw.bin")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, data) {
		t.Fatalf("status=%d body=%q", resp.StatusCode, body)
	}
	if n := hits.Load(); n != 3 {
		t.Fatalf("回源次数=%d, want 3", n)
	}
}

// TestAllClientsFail：三次都失败 → 首次 502，冷却期 503，且不再回源。
func TestAllClientsFail(t *testing.T) {
	var hits, fail atomic.Int32
	fail.Store(99)
	origin := httptest.NewServer(slowOrigin([]byte("x"), 0, &fail, &hits))
	defer origin.Close()
	_, ts := newTestProxy(t, origin.URL)

	resp, err := http.Get(ts.URL + "/f/fw.bin")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status=%d, want 502", resp.StatusCode)
	}
	if n := hits.Load(); n != 3 {
		t.Fatalf("回源次数=%d, want 3", n)
	}

	resp2, err := http.Get(ts.URL + "/f/fw.bin")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("冷却期 status=%d, want 503", resp2.StatusCode)
	}
	if n := hits.Load(); n != 3 {
		t.Fatalf("冷却期不应回源, hits=%d", n)
	}
}

// TestOSSAddresses 验证前缀选源、同名缓存隔离、目录创建与在线切换。
func TestOSSAddresses(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.ServeContent(w, r, "b.bin", time.Time{}, strings.NewReader(r.URL.Path))
	}))
	defer up.Close()
	cache := filepath.Join(t.TempDir(), "nested", "cache")
	cfg := Config{CacheDir: cache, Upstream: Upstream{Driver: "url", Addresses: []string{
		"a=" + up.URL + "/2/", "c=" + up.URL + "/3",
	}}}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for _, dir := range []string{"objects", "tmp"} {
		if st, err := os.Stat(filepath.Join(cache, dir)); err != nil || !st.IsDir() {
			t.Fatalf("missing %s: %v", dir, err)
		}
	}
	h := p.Handler()
	check := func(key string, code int, want string) {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/f/"+url.PathEscape(key), nil)
		if code == http.StatusPartialContent {
			req.Header.Set("Range", "bytes=3-")
		}
		h.ServeHTTP(rec, req)
		if rec.Code != code || (want != "" && rec.Body.String() != want) {
			t.Fatalf("%s: got %d %q, want %d %q", key, rec.Code, rec.Body.String(), code, want)
		}
	}
	check("a/b.bin", 200, "/2/b.bin")
	check("c/b.bin", 200, "/3/b.bin")
	check("a/b.bin", 206, "b.bin")
	check("unknown/b.bin", 404, "")
	check("a/", 404, "")
	if hits.Load() != 2 {
		t.Fatalf("got %d upstream requests", hits.Load())
	}
	check("c/nested/固件 1.bin", 200, "/3/nested/固件 1.bin")
	if err := p.SetOrigins([]string{"a=" + up.URL, "a=" + up.URL + "/4"}); err == nil {
		t.Fatal("duplicate prefix accepted")
	}
	check("a/b.bin", 200, "/2/b.bin")
	if err := p.SetOrigins([]string{"a=" + up.URL + "/4"}); err != nil {
		t.Fatal(err)
	}
	check("a/b.bin", 200, "/4/b.bin")
	check("c/b.bin", 404, "")
	if err := p.SetOrigins([]string{up.URL}); err != nil {
		t.Fatal(err)
	}
	check("a/b.bin", 200, "/a/b.bin")
}

// TestSignedOSSSources 验证签名驱动按前缀选择桶，切换后拒绝旧缓存键。
func TestSignedOSSSources(t *testing.T) {
	cfg := Upstream{Driver: "oss", Addresses: []string{
		"a=https://two.oss-cn-chengdu.aliyuncs.com",
		"c=https://three.oss-cn-chengdu.aliyuncs.com",
	}, OSS: OSS{AccessKey: "test", SecretKey: "test"}}
	p, err := New(Config{CacheDir: t.TempDir(), Upstream: cfg})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	s := p.f.(*sources)
	for key, host := range map[string]string{"a/b.bin": "two.oss-cn-chengdu.aliyuncs.com", "c/b.bin": "three.oss-cn-chengdu.aliyuncs.com"} {
		src, path := s.match(key)
		if src == nil || src.base.Host != host || path != "b.bin" {
			t.Fatalf("wrong signed route for %s", key)
		}
	}
	old, _ := s.CacheKey("a/b.bin")
	if err := p.SetOrigins([]string{"a=https://other.oss-cn-chengdu.aliyuncs.com"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(context.Background(), old, 0); err != contract.ErrNotFound {
		t.Fatalf("unexpected error %v", err)
	}
}

// TestProxyURL 验证按网卡选址、目录边界、转义和动态切换，不能把外部地址当作代理目标。
func TestProxyURL(t *testing.T) {
	p, err := New(Config{CacheDir: t.TempDir(), Upstream: Upstream{Driver: "url", Addresses: []string{
		"https://a.example.com/firmware", "https://b.example.com", "ota=https://a.example.com/firmware/ota",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	p.addr = "0.0.0.0:7001"
	cabinet := &net.TCPAddr{IP: net.ParseIP("172.168.18.1"), Port: 24901}
	local := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 24901}
	for raw, want := range map[string]string{
		"https://A.example.com/firmware/app.tar.zst":       "a/app.tar.zst",
		"https://a.example.com/firmware/ota/1+2%20%23.zip": "ota/1+2%20%23.zip",
		"https://b.example.com/dir/app.tar.zst":            "b/dir/app.tar.zst",
	} {
		got := p.ProxyURL(raw, cabinet)
		if got != "http://172.168.18.1:7001/f/"+want || p.ProxyURL(got, local) != got {
			t.Errorf("unexpected URL for %q: %q", raw, got)
		}
	}
	raw := "https://b.example.com/dir/fw.bin"
	if got := p.ProxyURL(raw, local); got != "http://127.0.0.1:7001/f/b/dir/fw.bin" {
		t.Fatal(got)
	}
	if got := p.ProxyURL(raw, nil); got != raw {
		t.Fatal(got)
	}
	for _, v := range []string{
		"", "flash.bin", "/mnt/usb/fw.bin", "https://a.example.com/firmware-dev/fw.bin",
		"http://b.example.com/fw.bin", "https://b.example.com.evil/fw.bin",
		"https://b.example.com:444/fw.bin", "https://user@b.example.com/fw.bin",
		raw + "?Signature=keep", raw + "#frag", "https://b.example.com/%2e%2e/a", "https://b.example.com/dir/",
	} {
		if got := p.ProxyURL(v, cabinet); got != v {
			t.Errorf("rewrote %q to %q", v, got)
		}
	}
	if err := p.SetOrigins([]string{"https://a.example.com"}); err != nil {
		t.Fatal(err)
	}
	if p.ProxyURL(raw, cabinet) != raw {
		t.Fatal("removed origin still active")
	}
	p.cfg.DownloadBaseURL = "http://gateway:9000/fw/"
	if got := p.ProxyURL("https://a.example.com/nested/fw.bin", cabinet); got != "http://gateway:9000/fw/f/nested/fw.bin" {
		t.Fatal(got)
	}
	var missing *Proxy
	if missing.ProxyURL(raw, cabinet) != raw {
		t.Fatal("missing proxy must preserve URL")
	}
}

// TestStartPortConflict 确认端口已占用时不会返回指向其他进程的下载链接。
func TestStartPortConflict(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cfg := Config{CacheDir: t.TempDir(), Upstream: Upstream{Driver: "url", Addresses: []string{"https://a.example.com"}}}
	if p, err := Start(cfg, ln.Addr().String()); err == nil {
		_ = p.Close()
		t.Fatal("unavailable listener accepted")
	}
}
