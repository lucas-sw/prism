package fileproxy

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 本文件是代理服（fileproxy）的回归测试集，按「一个缺陷一个用例」组织。
//
// 命名：z_ 前缀表示这些用例锁定框架内置行为，业务侧不需要维护。
// 覆盖范围：
//   - 缓存上限小于单个文件时不得自我淘汰（缓存抖动）
//   - 上游错误分类：404/403 透传、5xx 归 502、超时归 504
//   - 回源失败要传导给全部并发等待者，不能挂住
//   - 并发回源上限
//   - ClearCache 不得打断在途下载
//   - HEAD / Range / U 盘直读
//   - 签名正确性：V1 转义路径、V4 规范查询串与 Host

// startProxy 起一个指向 upstream 的代理，返回代理与 base URL。
func startProxy(t *testing.T, cfg Config) (*Proxy, string) {
	t.Helper()
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:0"
	}
	if cfg.CacheDir == "" {
		cfg.CacheDir = t.TempDir()
	}
	p, err := Start(cfg)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = p.Close(context.Background()) })
	return p, "http://" + p.Addr()
}

// TestZProxyOversizeFileIsNotEvicted 锁定缓存抖动缺陷。
//
// 回归背景：上限 1MB、单个升级包 2MB 时，淘汰会把刚写完的文件删掉，
// 下一次请求再次回源，缓存彻底失效（大包场景下等于没有缓存）。
func TestZProxyOversizeFileIsNotEvicted(t *testing.T) {
	payload := strings.Repeat("x", 2<<20)
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, payload)
	}))
	defer upstream.Close()

	p, base := startProxy(t, Config{OSSBase: upstream.URL, MaxSizeMB: 1})

	for i := 0; i < 3; i++ {
		resp, err := http.Get(base + "/oss/fw/big.bin")
		if err != nil {
			t.Fatalf("第 %d 次请求: %v", i+1, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || len(body) != len(payload) {
			t.Fatalf("第 %d 次请求失败: code=%d len=%d", i+1, resp.StatusCode, len(body))
		}
	}

	// 超大文件保留在缓存里：三次请求只回源一次。
	if got := hits.Load(); got != 1 {
		t.Fatalf("超大文件被自我淘汰，回源 %d 次（期望 1 次）", got)
	}
	if st := p.Status(); st.CacheCount != 1 {
		t.Fatalf("缓存应保留该文件: %+v", st)
	}
}

// TestZProxyUpstreamStatusMapping 锁定错误分类：能明确表达的语义必须透传。
func TestZProxyUpstreamStatusMapping(t *testing.T) {
	cases := []struct {
		name   string
		status int
		want   int
		header string
	}{
		{"文件不存在", http.StatusNotFound, http.StatusNotFound, ""},
		{"上游禁止", http.StatusForbidden, http.StatusForbidden, ""},
		{"上游故障", http.StatusInternalServerError, http.StatusBadGateway, ""},
		{"上游限流", http.StatusTooManyRequests, http.StatusBadGateway, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(c.status)
			}))
			defer upstream.Close()

			_, base := startProxy(t, Config{OSSBase: upstream.URL})
			resp, err := http.Get(base + "/oss/fw/missing.bin")
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			_, _ = io.Copy(io.Discard, resp.Body)
			if resp.StatusCode != c.want {
				t.Fatalf("上游 %d 应映射为 %d，实际 %d", c.status, c.want, resp.StatusCode)
			}
			// 失败原因要能被调用方读到，而不是只看到一句 gateway 错误。
			if h := resp.Header.Get("X-OTA-Error"); h == "" {
				t.Fatal("失败响应应带 X-OTA-Error 说明")
			}
		})
	}
}

// TestZProxyUpstreamTimeout 锁定超时映射为 504（可重试语义）。
func TestZProxyUpstreamTimeout(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(400 * time.Millisecond)
		_, _ = io.WriteString(w, "late")
	}))
	defer upstream.Close()

	_, base := startProxy(t, Config{
		OSSBase:         upstream.URL,
		DownloadTimeout: 80 * time.Millisecond,
	})
	resp, err := http.Get(base + "/oss/fw/slow.bin")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusGatewayTimeout {
		t.Fatalf("回源超时应为 504，实际 %d", resp.StatusCode)
	}
}

// TestZProxyDedupFailurePropagates 锁定失败要传导：并发等待者不能挂住。
func TestZProxyDedupFailurePropagates(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(60 * time.Millisecond)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()

	_, base := startProxy(t, Config{OSSBase: upstream.URL})

	const n = 5
	var wg sync.WaitGroup
	codes := make([]int, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			resp, err := http.Get(base + "/oss/fw/broken.bin")
			if err != nil {
				codes[idx] = -1
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			codes[idx] = resp.StatusCode
		}(i)
	}

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("并发等待者被挂住：失败没有传导")
	}

	for i, c := range codes {
		if c != http.StatusBadGateway {
			t.Fatalf("第 %d 个请求应为 502，实际 %d", i+1, c)
		}
	}
	// 并发失败也只打一次上游：去重对失败同样生效。
	if got := hits.Load(); got != 1 {
		t.Fatalf("失败的并发请求也只应回源 1 次，实际 %d 次", got)
	}
	// 失败后不落盘：下一次请求仍应回源（缓存不能存下半成品）。
	if st := statusOf(t, base); st.CacheCount != 0 {
		t.Fatalf("失败不应留下缓存: %+v", st)
	}
}

// statusOf 通过 /status 读取代理状态（避免测试里再持有一个 *Proxy）。
func statusOf(t *testing.T, base string) Status {
	t.Helper()
	resp, err := http.Get(base + "/status")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return decodeStatus(t, body)
}

// TestZProxyConcurrentLimit 锁定并发闸门：同时回源文件数不得超过上限。
func TestZProxyConcurrentLimit(t *testing.T) {
	var cur, peak atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := cur.Add(1)
		defer cur.Add(-1)
		for {
			old := peak.Load()
			if n <= old || peak.CompareAndSwap(old, n) {
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
		_, _ = io.WriteString(w, "body")
	}))
	defer upstream.Close()

	_, base := startProxy(t, Config{OSSBase: upstream.URL, MaxConcurrent: 2})

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			resp, err := http.Get(base + "/oss/fw/f" + string(rune('a'+idx)) + ".bin")
			if err != nil {
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}(i)
	}
	wg.Wait()

	if got := peak.Load(); got > 2 {
		t.Fatalf("同时回源 %d 个，超过上限 2", got)
	}
}

// TestZProxyClearCacheKeepsInflight 锁定 ClearCache 不得打断在途下载。
//
// 回归背景：清缓存用 RemoveAll 删目录，正在写 .tmp 的下载随后 rename 失败，
// 一次正常请求变成 502。
func TestZProxyClearCacheKeepsInflight(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(120 * time.Millisecond)
		_, _ = io.WriteString(w, "firmware-body")
	}))
	defer upstream.Close()

	p, base := startProxy(t, Config{OSSBase: upstream.URL})

	type result struct {
		code int
		body string
		err  error
	}
	got := make(chan result, 1)
	go func() {
		resp, err := http.Get(base + "/oss/fw/app.bin")
		if err != nil {
			got <- result{err: err}
			return
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		got <- result{code: resp.StatusCode, body: string(body)}
	}()

	// 等下载真正进入写盘阶段再清缓存。
	time.Sleep(50 * time.Millisecond)
	if err := p.ClearCache(); err != nil {
		t.Fatalf("clear cache: %v", err)
	}

	select {
	case r := <-got:
		if r.err != nil {
			t.Fatalf("在途下载被清缓存打断: %v", r.err)
		}
		if r.code != http.StatusOK || r.body != "firmware-body" {
			t.Fatalf("在途下载被破坏: code=%d body=%q", r.code, r.body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("在途下载超时")
	}
}

// TestZProxyHeadAndUSB 覆盖 HEAD 与 U 盘直读（含 Range）。
func TestZProxyHeadAndUSB(t *testing.T) {
	usbDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(usbDir, "ota.bin"), []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, base := startProxy(t, Config{USBDir: usbDir})

	// HEAD 只回头，不返体。
	resp, err := http.Head(base + "/usb/ota.bin")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(body) != 0 {
		t.Fatalf("HEAD: code=%d len=%d", resp.StatusCode, len(body))
	}
	if resp.ContentLength != 10 {
		t.Fatalf("HEAD 应带 Content-Length=10，实际 %d", resp.ContentLength)
	}
	if resp.Header.Get("X-OTA-Source") != "usb" {
		t.Fatalf("应标记来源 usb，实际 %q", resp.Header.Get("X-OTA-Source"))
	}

	// Range 断点续传。
	req, _ := http.NewRequest(http.MethodGet, base+"/usb/ota.bin", nil)
	req.Header.Set("Range", "bytes=2-5")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || string(body) != "2345" {
		t.Fatalf("Range: code=%d body=%q", resp.StatusCode, body)
	}
}

// TestZProxyUSBDisabled 锁定未配置 U 盘时的行为：明确 404，而不是空 200。
func TestZProxyUSBDisabled(t *testing.T) {
	_, base := startProxy(t, Config{})

	resp, err := http.Get(base + "/usb/anything.bin")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("未配置 usb_dir 应返回 404，实际 %d", resp.StatusCode)
	}

	// 清单接口返回空数组而不是 null，方便调用方直接遍历。
	listResp, err := http.Get(base + "/api/usb")
	if err != nil {
		t.Fatal(err)
	}
	defer listResp.Body.Close()
	raw, _ := io.ReadAll(listResp.Body)
	if strings.TrimSpace(string(raw)) != "[]" {
		t.Fatalf("空清单应为 []，实际 %q", string(raw))
	}
}

// TestZSignV1EscapedPath 锁定 V1 签名使用转义路径。
//
// URL.Path 是解码结果（含空格/中文），线上请求却是转义后的字节；
// 用解码后的路径签名必然 403 SignatureDoesNotMatch。
func TestZSignV1EscapedPath(t *testing.T) {
	const ak, sk = "AK", "SK"
	req, err := http.NewRequest(http.MethodGet, "http://bucket.example.com/fw/固件 v1.bin?versionId=7", nil)
	if err != nil {
		t.Fatal(err)
	}
	signer{ak: ak, sk: sk, mode: SignV1}.sign(req)

	// 按 OSS V1 规则独立重算：资源串必须是转义路径。
	resource := "/" + strings.TrimPrefix(req.URL.EscapedPath(), "/") + "?versionId=7"
	stringToSign := strings.Join([]string{
		http.MethodGet, "", "", req.Header.Get("Date"), resource,
	}, "\n")
	mac := hmac.New(sha1.New, []byte(sk))
	mac.Write([]byte(stringToSign))
	want := "OSS " + ak + ":" + base64.StdEncoding.EncodeToString(mac.Sum(nil))

	if got := req.Header.Get("Authorization"); got != want {
		t.Fatalf("V1 签名不一致\n got: %s\nwant: %s\nresource: %s", got, want, resource)
	}
	if strings.Contains(resource, " ") {
		t.Fatalf("资源串里不应出现未转义空格: %q", resource)
	}
}

// TestZCanonicalQueryRFC3986 锁定 V4 规范查询串使用 %20 而非 '+'。
func TestZCanonicalQueryRFC3986(t *testing.T) {
	q := url.Values{}
	q.Set("prefix", "a b")
	q.Add("list", "x*y")
	q.Set("empty", "")

	got := canonicalQueryString(q)
	want := "empty=&list=x%2Ay&prefix=a%20b"
	if got != want {
		t.Fatalf("规范查询串\n got: %s\nwant: %s", got, want)
	}
	if strings.Contains(got, "+") {
		t.Fatalf("规范查询串不得使用 '+': %s", got)
	}

	// 空查询 → 空串（参与签名的必须是稳定值，不能是随机的）。
	if s := canonicalQueryString(url.Values{}); s != "" {
		t.Fatalf("空查询应为空串，实际 %q", s)
	}

	// 同键多值必须按键再按值排序，保证签名稳定。
	multi := url.Values{}
	multi.Add("k", "b")
	multi.Add("k", "a")
	if s := canonicalQueryString(multi); s != "k=a&k=b" {
		t.Fatalf("多值排序错误: %s", s)
	}
}

// TestZSignV4HostAndAuthorization 锁定 V4 的 Host 走 req.Host 且头部齐全。
func TestZSignV4HostAndAuthorization(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "http://minio.example.com:9000/fw/app.bin", nil)
	if err != nil {
		t.Fatal(err)
	}
	signer{ak: "AK", sk: "SK", mode: SignV4, region: "cn-hangzhou"}.sign(req)

	if req.Host != "minio.example.com:9000" {
		t.Fatalf("Host 应写入 req.Host，实际 %q", req.Host)
	}
	// 只塞 Header 不生效：Go Transport 会忽略 Header 里的 Host。
	if h := req.Header.Get("Host"); h != "" {
		t.Fatalf("不应再往 Header 写 Host，实际 %q", h)
	}
	auth := req.Header.Get("Authorization")
	for _, want := range []string{"AWS4-HMAC-SHA256", "Credential=AK/", "/cn-hangzhou/s3/aws4_request",
		"SignedHeaders=host;x-amz-content-sha256;x-amz-date", "Signature="} {
		if !strings.Contains(auth, want) {
			t.Fatalf("Authorization 缺少 %q:\n%s", want, auth)
		}
	}
	if req.Header.Get("X-Amz-Date") == "" || req.Header.Get("X-Amz-Content-Sha256") == "" {
		t.Fatal("V4 必须带 X-Amz-Date 与 X-Amz-Content-Sha256")
	}
}

// TestZProxyStatusPending 锁定 /status 能反映在途回源数。
func TestZProxyStatusPending(t *testing.T) {
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		_, _ = io.WriteString(w, "ok")
	}))
	defer upstream.Close()
	defer close(release)

	_, base := startProxy(t, Config{OSSBase: upstream.URL, MaxConcurrent: 4})

	go func() {
		resp, err := http.Get(base + "/oss/fw/pending.bin")
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}()

	// 等待回源进入在途状态。
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st := statusOf(t, base); st.Pending > 0 {
			if st.MaxConcurrent != 4 {
				t.Fatalf("MaxConcurrent 应为 4，实际 %d", st.MaxConcurrent)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("在途回源没有被 /status 反映出来")
}

// TestZProxyBaseURL 锁定 BaseURL 推导：0.0.0.0 回落 127.0.0.1，self_addr 可覆盖。
func TestZProxyBaseURL(t *testing.T) {
	p, err := Start(Config{Addr: "127.0.0.1:0", CacheDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close(context.Background()) }()
	if got := p.BaseURL(); !strings.HasPrefix(got, "http://127.0.0.1:") {
		t.Fatalf("BaseURL = %q", got)
	}

	p2, err := Start(Config{Addr: "127.0.0.1:0", CacheDir: t.TempDir(), SelfAddr: "http://192.168.1.10:8080/"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p2.Close(context.Background()) }()
	if got := p2.BaseURL(); got != "http://192.168.1.10:8080" {
		t.Fatalf("self_addr 覆盖失败: %q", got)
	}
}

// decodeStatus 解析 /status 的 JSON。
func decodeStatus(t *testing.T, body []byte) Status {
	t.Helper()
	var st Status
	if err := json.Unmarshal(body, &st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	return st
}

// TestZProxyEvictsAgedFiles 证明淘汰确实会删「旧」文件（避免保护逻辑把淘汰关死）。
func TestZProxyEvictsAgedFiles(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-2 * time.Hour)
	for _, name := range []string{"oldest.bin", "newer.bin"} {
		fp := filepath.Join(dir, name)
		if err := os.WriteFile(fp, make([]byte, 1<<20), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(fp, old, old); err != nil {
			t.Fatal(err)
		}
		old = old.Add(time.Minute) // newer.bin 稍「新」一点
	}

	p := &Proxy{cfg: Config{CacheDir: dir, MaxSizeMB: 1}}
	p.evictIfNeeded("")

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("应淘汰到上限以内，剩余 %d 个文件", len(entries))
	}
	if entries[0].Name() != "newer.bin" {
		t.Fatalf("应先淘汰最久未访问的文件，实际保留 %s", entries[0].Name())
	}
}

// TestZProxyEvictProtectsFresh 证明宽限期内的文件不受淘汰影响。
func TestZProxyEvictProtectsFresh(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "fresh.bin")
	if err := os.WriteFile(fp, make([]byte, 2<<20), 0o644); err != nil {
		t.Fatal(err)
	}

	p := &Proxy{cfg: Config{CacheDir: dir, MaxSizeMB: 1}}
	p.evictIfNeeded("")

	if _, err := os.Stat(fp); err != nil {
		t.Fatalf("刚写入的文件不应被淘汰: %v", err)
	}
}

// TestZProxyURLHelpers 锁定业务拼地址的入口：转义、去前导斜杠、BaseURL 一致。
//
// 业务下发下载地址时用的就是这两个方法，文件名带空格/中文是常态
// （「固件 v2.bin」），拼错就是设备侧 404。
func TestZProxyURLHelpers(t *testing.T) {
	p := &Proxy{cfg: Config{SelfAddr: "http://192.168.1.10:8080"}}
	ln := &fakeListener{addr: "0.0.0.0:8080"}
	p.ln = ln

	cases := []struct {
		rel     string
		wantOSS string
		wantUSB string
	}{
		{"fw/app.bin", "http://192.168.1.10:8080/oss/fw/app.bin", "http://192.168.1.10:8080/usb/fw/app.bin"},
		{"/fw/app.bin", "http://192.168.1.10:8080/oss/fw/app.bin", "http://192.168.1.10:8080/usb/fw/app.bin"},
		{"fw/固件 v2.bin", "http://192.168.1.10:8080/oss/fw/%E5%9B%BA%E4%BB%B6%20v2.bin", "http://192.168.1.10:8080/usb/fw/%E5%9B%BA%E4%BB%B6%20v2.bin"},
	}
	for _, c := range cases {
		if got := p.OSSURL(c.rel); got != c.wantOSS {
			t.Fatalf("OSSURL(%q)\n got: %s\nwant: %s", c.rel, got, c.wantOSS)
		}
		if got := p.USBURL(c.rel); got != c.wantUSB {
			t.Fatalf("USBURL(%q)\n got: %s\nwant: %s", c.rel, got, c.wantUSB)
		}
	}

	// 空路径退化成目录根，不能拼出 "/oss//"。
	if got := p.OSSURL(""); got != "http://192.168.1.10:8080/oss/" {
		t.Fatalf("空 rel 拼接异常: %q", got)
	}
}

// fakeListener 让 BaseURL 能取到一个稳定的监听地址（不真正开端口）。
type fakeListener struct {
	addr string
}

func (f *fakeListener) Accept() (net.Conn, error) { return nil, io.EOF }
func (f *fakeListener) Close() error              { return nil }
func (f *fakeListener) Addr() net.Addr            { return fakeAddr(f.addr) }

type fakeAddr string

func (a fakeAddr) Network() string { return "tcp" }
func (a fakeAddr) String() string  { return string(a) }
