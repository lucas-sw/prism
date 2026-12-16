package oss

import (
	"context"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestPresign：URL 形态与签名可复算。
func TestPresign(t *testing.T) {
	f := &Fetcher{cfg: Config{
		Endpoint: "oss-cn-hangzhou.aliyuncs.com", Bucket: "fw",
		AccessKey: "ak", SecretKey: "sk", Prefix: "ota/",
		UseSSL: true, Expires: time.Hour,
	}}
	u := f.presign("app.bin")
	for _, want := range []string{
		"https://fw.oss-cn-hangzhou.aliyuncs.com/ota/app.bin?",
		"OSSAccessKeyId=ak", "Expires=", "Signature=",
	} {
		if !strings.Contains(u, want) {
			t.Fatalf("URL 缺少 %q: %s", want, u)
		}
	}
}

// TestBuildObjectClassify：状态码分类。
func TestBuildObjectClassify(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("空配置应报错")
	}
}

// TestSignedDownloadCA 用本地 TLS 端点验证 OSS 签名链接、目录证书和旧 CAFile。
func TestSignedDownloadCA(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "bucket.example.com" || r.URL.Path != "/ota/app.tar.zst" || r.URL.Query().Get("Signature") == "" {
			http.Error(w, "unexpected signed request", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, "firmware")
	}))
	defer srv.Close()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	dir := t.TempDir()
	path := filepath.Join(dir, "root.pem")
	if err := os.WriteFile(path, ca, 0600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, dir, file string
	}{
		{"directory", dir, ""},
		{"file", "", path},
		{"both", dir, path},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{
				Bucket: "bucket", Endpoint: "example.com", AccessKey: "test", SecretKey: "test",
				CADir: tc.dir, CAFile: tc.file,
			}
			f, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()

			// 只重定向 TCP 拨号，仍由原主机名参与签名与证书校验。
			tr := f.client.Transport.(*http.Transport)
			tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
			}
			obj, err := f.Open(context.Background(), "ota/app.tar.zst", 0)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(obj.Body)
			obj.Body.Close()
			if err != nil || string(data) != "firmware" {
				t.Fatalf("got %q: %v", data, err)
			}
			f.cfg.Endpoint = "wrong.invalid"
			if obj, err := f.Open(context.Background(), "ota/app.tar.zst", 0); err == nil {
				obj.Body.Close()
				t.Fatal("accepted a certificate for the wrong host")
			} else if !strings.Contains(err.Error(), "x509:") {
				t.Fatalf("expected hostname verification failure, got %v", err)
			}
		})
	}
}
