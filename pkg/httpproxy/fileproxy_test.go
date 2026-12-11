package httpproxy

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
