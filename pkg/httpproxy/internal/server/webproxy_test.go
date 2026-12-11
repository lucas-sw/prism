package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// TestWebProxy：透传下载、Range、HEAD。
func TestWebProxy(t *testing.T) {
	data := strings.Repeat("0123456789", 100)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "x.bin", time.Time{}, strings.NewReader(data))
	}))
	defer origin.Close()

	h := &Handler{Web: &WebProxy{AllowPrivate: true}}
	ts := httptest.NewServer(h)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/proxy?url=" + urlq(origin.URL+"/x.bin"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(body) != data {
		t.Fatalf("status=%d len=%d", resp.StatusCode, len(body))
	}

	// Range 透传
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/proxy?url="+urlq(origin.URL+"/x.bin"), nil)
	req.Header.Set("Range", "bytes=10-19")
	r2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Body.Close()
	b2, _ := io.ReadAll(r2.Body)
	if r2.StatusCode != http.StatusPartialContent || string(b2) != data[10:20] {
		t.Fatalf("range status=%d body=%q", r2.StatusCode, b2)
	}
}

// TestWebProxyBlocksPrivate：默认拒绝回环地址（SSRF 防护）。
func TestWebProxyBlocksPrivate(t *testing.T) {
	h := &Handler{Web: &WebProxy{}} // AllowPrivate=false
	ts := httptest.NewServer(h)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/proxy?url=" + urlq("http://127.0.0.1:9/x"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status=%d, want 403", resp.StatusCode)
	}
}

// TestWebProxyDisabled：未启用时 404。
func TestWebProxyDisabled(t *testing.T) {
	ts := httptest.NewServer(&Handler{})
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/proxy?url=http%3A%2F%2Fexample.com")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status=%d, want 404", resp.StatusCode)
	}
}

// helpers
func urlq(s string) string { return url.QueryEscape(s) }
