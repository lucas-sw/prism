package fsync

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/klauspost/compress/zstd"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCloudRoundTrip(t *testing.T) {
	for _, tc := range []struct{ provider, region, domain string }{
		{"oss", "cn-hangzhou", "s3.oss-cn-hangzhou.aliyuncs.com"},
		{"obs", "cn-north-4", "obs.cn-north-4.myhuaweicloud.com"},
		{"qiniu", "cn-east-1", "s3.cn-east-1.qiniucs.com"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir+"/nested/文 +#.json", "config")
			write(t, dir+"/blank", "")
			var blob []byte
			var key string
			client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				auth := r.Header.Get("Authorization")
				if r.URL.Scheme != "https" || r.URL.Host != "test-bucket."+tc.domain || !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=test/") || !strings.Contains(auth, "/"+tc.region+"/s3/aws4_request") || !strings.Contains(auth, "Signature=") || r.Header.Get("X-Amz-Date") == "" {
					t.Fatalf("invalid signed request %v %s", r.URL, auth)
				}
				var body []byte
				digest := hash(nil)
				switch r.Method {
				case "PUT":
					var err error
					blob, err = io.ReadAll(r.Body)
					check(t, err)
					r.Body.Close()
					digest = hash(blob)
					key = "/test%20%2B%23/releases/" + digest + ".tar.zst"
				case "GET":
					body = blob
				default:
					t.Fatal(r.Method)
				}
				if tc.provider == "obs" {
					digest = "UNSIGNED-PAYLOAD"
				}
				if r.URL.EscapedPath() != key || r.Header.Get("X-Amz-Content-Sha256") != digest {
					t.Fatal(r.URL, r.Header)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
			})}
			target := Target{Client: client, Store: &ObjectStore{Provider: tc.provider, Region: tc.region, Bucket: "test-bucket", Prefix: "test +#", AccessKey: "test", SecretKey: "dummy"}}
			id, err := CompressUpload(dir, target)
			check(t, err)
			if bin, err := exec.LookPath("zstd"); err == nil {
				cmd := exec.Command(bin, "-t", "-q", "-")
				cmd.Stdin = bytes.NewReader(blob)
				check(t, cmd.Run())
			}
			dest := filepath.Join(t.TempDir(), "v1")
			check(t, DownloadExtract(target, id, dest))
			b, err := os.ReadFile(dest + "/nested/文 +#.json")
			check(t, err)
			if string(b) != "config" {
				t.Fatal("content changed")
			}
			if _, err = os.Stat(dest + "/blank"); err != nil {
				t.Fatal(err)
			}
			if DownloadExtract(target, id, dest) == nil {
				t.Fatal("overwrote existing release")
			}
			blob[0] ^= 1
			if DownloadExtract(target, id, dest+"2") == nil {
				t.Fatal("corrupt download")
			}
			if _, err = os.Stat(dest + "2"); !os.IsNotExist(err) {
				t.Fatal("partial release")
			}
		})
	}
}

func TestUnsafeArchive(t *testing.T) {
	for _, h := range []*tar.Header{
		{Name: "../escape", Typeflag: tar.TypeReg},
		{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "../escape"},
		{Name: "large", Typeflag: tar.TypeReg, Size: 11},
	} {
		var buf bytes.Buffer
		enc, err := zstd.NewWriter(&buf, zstd.WithWindowSize(1<<20), zstd.WithEncoderConcurrency(1))
		check(t, err)
		tw := tar.NewWriter(enc)
		check(t, tw.WriteHeader(h))
		_, err = tw.Write(make([]byte, h.Size))
		check(t, err)
		check(t, tw.Close())
		check(t, enc.Close())
		root := t.TempDir()
		dir := root + "/out"
		check(t, os.Mkdir(dir, 0700))
		if unpack(buf.Bytes(), dir, 10) == nil {
			t.Fatal(h.Name)
		}
		if _, e := os.Stat(root + "/escape"); !os.IsNotExist(e) {
			t.Fatal("escaped")
		}
	}
}

func TestBatch(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.URL.Path == "/a" && n < 5 {
			w.WriteHeader(503)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	for _, k := range []string{"a", "b", "c", "d"} {
		write(t, dir+"/"+k, k)
	}
	s, err := New(Config{Target: Target{Endpoint: srv.URL}, Dir: dir, CacheDir: t.TempDir(), BatchSize: 2})
	check(t, err)
	ctx := context.Background()
	check(t, s.Scan(ctx))
	if s.Report(ctx) == nil || calls.Load() != 2 || len(s.Pending()) != 3 {
		t.Fatal("first batch")
	}
	check(t, s.Report(ctx))
	if calls.Load() != 4 || strings.Join(s.Pending(), ",") != "a" {
		t.Fatal("starved", s.Pending())
	}
	check(t, s.Report(ctx))
	if calls.Load() != 5 || len(s.Pending()) != 0 {
		t.Fatal("retry")
	}
}

func BenchmarkCompressUpload(b *testing.B) {
	dir := b.TempDir()
	data := bytes.Repeat([]byte("abcdef12"), 8192)
	if err := os.WriteFile(dir+"/config", data, 0600); err != nil {
		b.Fatal(err)
	}
	target := Target{Endpoint: "https://example.org", Client: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		r.Body.Close()
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})}}
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := CompressUpload(dir, target); err != nil {
			b.Fatal(err)
		}
	}
}
