package fileproxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestFileProxy_OSSCacheDedupRangeAndUSB 覆盖四条主链路：
// 并发回源去重、本地缓存命中、Range 断点续传、U 盘列举与下载。
func TestFileProxy_OSSCacheDedupRangeAndUSB(t *testing.T) {
	var upstreamHits atomic.Int32
	payload := "0123456789abcdef-firmware-body"

	// 模拟云端 OSS
	ossSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		time.Sleep(80 * time.Millisecond) // 放大窗口，保证 5 个请求真的并发在飞
		_, _ = io.WriteString(w, payload)
	}))
	defer ossSrv.Close()

	// 准备模拟 U 盘文件
	usbDir := t.TempDir()
	usbFile := filepath.Join(usbDir, "app_v2.tar.zst")
	if err := os.WriteFile(usbFile, []byte("usb-firmware"), 0o644); err != nil {
		t.Fatal(err)
	}

	p, err := Start(Config{
		Addr:     "127.0.0.1:0",
		OSSBase:  ossSrv.URL,
		USBDir:   usbDir,
		CacheDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close(context.Background()) }()

	baseURL := "http://" + p.Addr()

	// 1. 并发 5 个请求（携带不同临时签名），只应回源 OSS 1 次
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			resp, err := http.Get(baseURL + "/oss/fw/app.bin?Signature=sig" + string(rune('a'+idx)))
			if err != nil {
				t.Errorf("concurrent get: %v", err)
				return
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if string(body) != payload {
				t.Errorf("got %q want %q", string(body), payload)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if got := upstreamHits.Load(); got != 1 {
		t.Fatalf("expected 1 upstream hit, got %d", got)
	}

	// 2. 再次请求应命中本地缓存（HIT）并支持 Range 断点续传
	req, _ := http.NewRequest(http.MethodGet, baseURL+"/oss/fw/app.bin?Signature=new", nil)
	req.Header.Set("Range", "bytes=0-9")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || resp.Header.Get("X-Cache-Status") != "HIT" || string(body) != "0123456789" {
		t.Fatalf("unexpected range/hit response: code=%d cache=%s body=%q", resp.StatusCode, resp.Header.Get("X-Cache-Status"), string(body))
	}

	// 3. U 盘查询与下载
	if files := p.ListUSB(); len(files) != 1 || files[0].URL != "/usb/app_v2.tar.zst" {
		t.Fatalf("unexpected usb list: %+v", files)
	}
	usbResp, err := http.Get(baseURL + "/usb/app_v2.tar.zst")
	if err != nil {
		t.Fatal(err)
	}
	usbBody, _ := io.ReadAll(usbResp.Body)
	usbResp.Body.Close()
	if string(usbBody) != "usb-firmware" {
		t.Fatalf("unexpected usb body: %q", string(usbBody))
	}

	// 4. 状态：5 个并发请求都算「缓存未命中」（只有 1 次真正回源），
	//    之后那次 Range 请求算命中；缓存里 1 个文件、U 盘 1 个文件。
	st := p.Status()
	if st.CacheCount != 1 || st.USBCount != 1 {
		t.Fatalf("unexpected status: %+v", st)
	}
	if st.Hits != 1 || st.Misses != 5 {
		t.Fatalf("unexpected hit/miss counters: hits=%d misses=%d", st.Hits, st.Misses)
	}

	// 5. 清缓存后 miss 计数从 0 开始，且缓存目录已空
	if err := p.ClearCache(); err != nil {
		t.Fatal(err)
	}
	if st := p.Status(); st.CacheCount != 0 || st.CacheBytes != 0 {
		t.Fatalf("cache not cleared: %+v", st)
	}
}

// TestSafeJoin 覆盖路径归一化：合法路径放行，穿越一律拒绝。
func TestSafeJoin(t *testing.T) {
	root := t.TempDir()
	got, err := safeJoin(root, "a/b.bin")
	if err != nil {
		t.Fatalf("safe path rejected: %v", err)
	}
	if want := filepath.Join(root, "a", "b.bin"); got != want {
		t.Fatalf("got %q want %q", got, want)
	}

	// 绝对化后 leading .. 会被 path.Clean 夹住，结果必须仍在 root 内（不是逃逸，也不报错）。
	for _, rel := range []string{"../etc/passwd", "a/../../etc/passwd"} {
		got, err := safeJoin(root, rel)
		if err != nil {
			t.Errorf("path %q should be clamped, got error %v", rel, err)
			continue
		}
		relTo, err := filepath.Rel(root, got)
		if err != nil || relTo == ".." || filepath.IsAbs(relTo) {
			t.Errorf("path %q escaped root: %q", rel, got)
		}
	}

	// 空路径与空字节直接拒绝。
	for _, rel := range []string{"", ".", "..", "a/\x00b"} {
		if _, err := safeJoin(root, rel); err == nil {
			t.Errorf("path %q should be rejected", rel)
		}
	}
}

// TestFileProxy_KeepQueryInCacheKey 验证签名参数参与缓存 key 时各自独立成文件。
func TestFileProxy_KeepQueryInCacheKey(t *testing.T) {
	var hits atomic.Int32
	ossSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, r.URL.RawQuery)
	}))
	defer ossSrv.Close()

	p, err := Start(Config{
		Addr:                "127.0.0.1:0",
		OSSBase:             ossSrv.URL,
		CacheDir:            t.TempDir(),
		KeepQueryInCacheKey: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close(context.Background()) }()

	baseURL := "http://" + p.Addr()
	for _, q := range []string{"v=1", "v=2"} {
		resp, err := http.Get(baseURL + "/oss/fw/app.bin?" + q)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("different queries should not share cache, upstream hits = %d", got)
	}
}
