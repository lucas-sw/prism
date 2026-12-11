// Command httpproxy-selftest 是 httpproxy 的分阶段自测器。
//
// 它不只检查最终 200，而是逐项验证：
//
//	HEAD 元数据 / Range / 完整下载 / 缓存命中 / 并发单飞 /
//	进程重启复用 / 上游失败重试与冷却 / Observer 事件
//
// 默认启动一个受控的本地 HTTP 源站，输出可重复的链路报告；
// 也可以用 -url 指向真实对象做冒烟。
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lucas-sw/prism/pkg/httpproxy"
)

type stage struct {
	Name   string
	OK     bool
	Detail string
}

type report struct {
	mu     sync.Mutex
	stages []stage
}

func (r *report) add(name string, ok bool, format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stages = append(r.stages, stage{Name: name, OK: ok, Detail: fmt.Sprintf(format, args...)})
}

func (r *report) print() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	fmt.Printf("\n%-22s %-4s %s\n", "STAGE", "OK", "DETAIL")
	all := true
	for _, s := range r.stages {
		mark := "✓"
		if !s.OK {
			mark = "✗"
			all = false
		}
		fmt.Printf("%-22s %-4s %s\n", s.Name, mark, s.Detail)
	}
	return all
}

type obs struct {
	mu       sync.Mutex
	requests int
	fetches  int
	states   int
	lastReq  httpproxy.RequestEvent
	lastFet  httpproxy.FetchEvent
}

func (o *obs) Request(ev httpproxy.RequestEvent) {
	o.mu.Lock()
	o.requests++
	o.lastReq = ev
	o.mu.Unlock()
}

func (o *obs) Fetch(ev httpproxy.FetchEvent) {
	o.mu.Lock()
	o.fetches++
	o.lastFet = ev
	o.mu.Unlock()
}

func (o *obs) State(httpproxy.StateEvent) {
	o.mu.Lock()
	o.states++
	o.mu.Unlock()
}

func (o *obs) snapshot() (int, int, int, httpproxy.RequestEvent, httpproxy.FetchEvent) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.requests, o.fetches, o.states, o.lastReq, o.lastFet
}

type mockOSS struct {
	payload []byte
	mu      sync.Mutex
	hits    map[string]int
}

func newMockOSS(size int) *mockOSS {
	p := make([]byte, size)
	for i := range p {
		p[i] = byte('a' + i%26)
	}
	return &mockOSS{payload: p, hits: make(map[string]int)}
}

func (m *mockOSS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	m.hits[r.URL.Path]++
	m.mu.Unlock()
	if strings.HasSuffix(r.URL.Path, "/fail.bin") {
		http.Error(w, "boom", http.StatusInternalServerError)
		return
	}
	start, end, ok := parseRange(r.Header.Get("Range"), int64(len(m.payload)))
	if !ok {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(m.payload)))
		http.Error(w, "range", http.StatusRequestedRangeNotSatisfiable)
		return
	}
	w.Header().Set("ETag", `"selftest-etag"`)
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Type", "application/octet-stream")
	if start > 0 || r.Header.Get("Range") != "" {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(m.payload)))
		w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.Header().Set("Content-Length", strconv.Itoa(len(m.payload)))
		w.WriteHeader(http.StatusOK)
	}
	_, _ = w.Write(m.payload[start : end+1])
}

func (m *mockOSS) hit(path string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hits[path]
}

func parseRange(h string, size int64) (int64, int64, bool) {
	if strings.TrimSpace(h) == "" {
		return 0, size - 1, true
	}
	if !strings.HasPrefix(h, "bytes=") {
		return 0, 0, false
	}
	spec := strings.TrimPrefix(h, "bytes=")
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}
	start, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || start < 0 || start >= size {
		return 0, 0, false
	}
	end := size - 1
	if parts[1] != "" {
		end, err = strconv.ParseInt(parts[1], 10, 64)
		if err != nil || end < start {
			return 0, 0, false
		}
		if end >= size {
			end = size - 1
		}
	}
	return start, end, true
}

func hash(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func newProxy(cache string, up httpproxy.Upstream, o *obs) (*httpproxy.Proxy, error) {
	return httpproxy.New(httpproxy.Config{
		CacheDir: cache,
		MaxSize:  64 << 20,
		Log:      false,
		Upstream: up,
		Observer: o,
	})
}

func main() {
	realURL := flag.String("url", "", "真实对象 URL 模板（含 {key} 或固定地址）；为空则用本地 mock")
	key := flag.String("key", "selftest.bin", "对象 key")
	full := flag.Bool("full", true, "是否下载完整对象；真实 1GB 对象建议 -full=false")
	ossEndpoint := flag.String("oss-endpoint", "", "阿里云 OSS endpoint，如 oss-cn-chengdu.aliyuncs.com")
	ossBucket := flag.String("oss-bucket", "", "OSS bucket")
	ossAK := flag.String("oss-ak", "", "OSS AccessKey")
	ossSK := flag.String("oss-sk", "", "OSS SecretKey")
	ossPrefix := flag.String("oss-prefix", "", "OSS key 前缀")
	clients := flag.Int("clients", 4, "并发客户端数")
	size := flag.Int("size", 8<<20, "本地 mock 对象大小")
	timeout := flag.Duration("timeout", 30*time.Second, "单阶段超时")
	flag.Parse()

	rep := &report{}
	o := &obs{}
	cache, err := os.MkdirTemp("", "httpproxy-selftest-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(cache)

	var upstream httpproxy.Upstream
	var mock *mockOSS
	var mockSrv *httptest.Server
	if *ossEndpoint != "" {
		upstream = httpproxy.Upstream{
			Driver: "oss",
			OSS: httpproxy.OSS{
				Endpoint: *ossEndpoint, Bucket: *ossBucket,
				AccessKey: *ossAK, SecretKey: *ossSK, Prefix: *ossPrefix,
			},
		}
	} else if *realURL != "" {
		upstream = httpproxy.Upstream{Driver: "url", URL: httpproxy.URLOrigin{Template: *realURL}}
	} else {
		mock = newMockOSS(*size)
		mockSrv = httptest.NewServer(mock)
		defer mockSrv.Close()
		upstream = httpproxy.Upstream{Driver: "http", HTTP: httpproxy.HTTPOrigin{Base: mockSrv.URL}}
	}

	p, err := newProxy(cache, upstream, o)
	if err != nil {
		panic(err)
	}
	srv := httptest.NewServer(p.Handler())
	defer srv.Close()
	keyName := *key
	base := srv.URL + "/f/" + keyName

	client := &http.Client{Timeout: *timeout}
	run := func(name string, fn func() error) {
		start := time.Now()
		err := fn()
		rep.add(name, err == nil, "%v (%.1fms)", detail(err), float64(time.Since(start).Microseconds())/1000)
	}

	// 1. HEAD：即使没有完整缓存，也要能拿到元数据。
	var headLen int64
	run("HEAD", func() error {
		req, _ := http.NewRequest(http.MethodHead, base, nil)
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		headLen = resp.ContentLength
		if resp.StatusCode != 200 {
			return fmt.Errorf("status=%d", resp.StatusCode)
		}
		if resp.Header.Get("Accept-Ranges") != "bytes" {
			return fmt.Errorf("no accept-ranges")
		}
		return nil
	})

	// 2. Range：首段 partial，不能等完整文件。
	var rangeBody []byte
	run("Range", func() error {
		req, _ := http.NewRequest(http.MethodGet, base, nil)
		req.Header.Set("Range", "bytes=0-1023")
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		rangeBody, _ = io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusPartialContent || len(rangeBody) != 1024 {
			return fmt.Errorf("status=%d bytes=%d", resp.StatusCode, len(rangeBody))
		}
		if mock != nil && !bytes.Equal(rangeBody, mock.payload[:1024]) {
			return fmt.Errorf("range bytes mismatch")
		}
		return nil
	})

	// 3. 完整读取（本地 mock 校验 hash；真实 URL 只校验长度）。
	var fullBody []byte
	if *full {
		run("Full download", func() error {
			resp, err := client.Get(base)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			fullBody, err = io.ReadAll(resp.Body)
			if err != nil {
				return err
			}
			if resp.StatusCode != 200 {
				return fmt.Errorf("status=%d", resp.StatusCode)
			}
			if mock != nil {
				if !bytes.Equal(fullBody, mock.payload) {
					return fmt.Errorf("hash mismatch %s", hash(fullBody))
				}
			}
			return nil
		})
	}

	// 4. 缓存命中：第二次完整读取不应再回源。
	fetchesBefore := p.Stats().Fetches
	if *full {
		run("Cache hit", func() error {
			resp, err := client.Get(base)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			if !bytes.Equal(b, fullBody) {
				return fmt.Errorf("body changed")
			}
			after := p.Stats().Fetches
			if after != fetchesBefore {
				return fmt.Errorf("fetches %d -> %d", fetchesBefore, after)
			}
			return nil
		})
	}

	// 5. 并发：新 key 只允许一次回源。
	if *full {
		concKey := "concurrent.bin"
		concURL := srv.URL + "/f/" + concKey
		fetchesBefore = p.Stats().Fetches
		run("Concurrency", func() error {
			var wg sync.WaitGroup
			errs := make(chan error, *clients)
			start := make(chan struct{})
			for i := 0; i < *clients; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					req, _ := http.NewRequest(http.MethodGet, concURL, nil)
					req.Header.Set("Range", "bytes=0-1023")
					resp, err := client.Do(req)
					if err != nil {
						errs <- err
						return
					}
					defer resp.Body.Close()
					b, _ := io.ReadAll(resp.Body)
					if resp.StatusCode != http.StatusPartialContent || len(b) != 1024 {
						errs <- fmt.Errorf("status=%d len=%d", resp.StatusCode, len(b))
					}
				}()
			}
			close(start)
			wg.Wait()
			close(errs)
			for err := range errs {
				return err
			}
			if got := p.Stats().Fetches - fetchesBefore; got != 1 {
				return fmt.Errorf("upstream fetches=%d, want 1", got)
			}
			return nil
		})
	}

	// 6. 重启后复用 .bin。
	if *full {
		run("Restart reuse", func() error {
			_ = p.Close()
			p2, err := newProxy(cache, upstream, o)
			if err != nil {
				return err
			}
			defer p2.Close()
			srv2 := httptest.NewServer(p2.Handler())
			defer srv2.Close()
			resp, err := client.Get(srv2.URL + "/f/" + keyName)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			if !bytes.Equal(b, fullBody) {
				return fmt.Errorf("body mismatch")
			}
			if p2.Stats().Fetches != 0 {
				return fmt.Errorf("fetches=%d, want 0", p2.Stats().Fetches)
			}
			return nil
		})
	}

	// 7. 失败重试 + 冷却（本地 mock 才可控制）。
	if mock != nil {
		run("Failure cooldown", func() error {
			failURL := srv.URL + "/f/fail.bin"
			resp, err := client.Get(failURL)
			if err != nil {
				return err
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusBadGateway {
				return fmt.Errorf("first status=%d", resp.StatusCode)
			}
			req, _ := http.NewRequest(http.MethodGet, failURL, nil)
			resp2, err := client.Do(req)
			if err != nil {
				return err
			}
			resp2.Body.Close()
			if resp2.StatusCode != http.StatusServiceUnavailable {
				return fmt.Errorf("cooldown status=%d", resp2.StatusCode)
			}
			if resp2.Header.Get("Retry-After") == "" {
				return fmt.Errorf("missing Retry-After")
			}
			return nil
		})
	}

	// 8. Observer 事件不是只看最终 body。
	reqN, fetchN, stateN, lastReq, lastFetch := o.snapshot()
	obsOK := reqN > 0
	if *full {
		obsOK = obsOK && fetchN > 0
	}
	rep.add("Observer", obsOK,
		"request=%d fetch=%d state=%d last_req_status=%d last_fetch_bytes=%d",
		reqN, fetchN, stateN, lastReq.Status, lastFetch.Bytes)

	// 输出服务端真实计数器，不只看客户端结果。
	st := p.Stats()
	if st.Requests == 0 && st.Fetches == 0 {
		rep.add("Stats", false, "requests=0 fetches=0")
	} else {
		rep.add("Stats", true, "requests=%d fetches=%d failed=%d bytes=%d",
			st.Requests, st.Fetches, st.Failed, st.BytesSent)
	}

	// HEAD 长度与完整下载长度一致性。
	if *full {
		if headLen > 0 && int64(len(fullBody)) != headLen {
			rep.add("Length", false, "head=%d body=%d", headLen, len(fullBody))
		} else {
			rep.add("Length", headLen > 0, "head=%d body=%d", headLen, len(fullBody))
		}
	}

	ok := rep.print()
	if !ok {
		os.Exit(1)
	}
	fmt.Println("\nALL STAGES PASSED")
}

func detail(err error) any {
	if err == nil {
		return "ok"
	}
	return err
}
