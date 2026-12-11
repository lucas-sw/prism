package fetch

import (
	"strings"
	"testing"
	"time"
)

// TestPresignShapes：各云厂商的预签名 URL 形态。
func TestPresignShapes(t *testing.T) {
	base := BaseConfig{UseSSL: true, Expires: time.Hour}

	cases := []struct {
		name string
		url  string
		want []string
	}{
		{
			name: "oss",
			url: (&ossFetcher{cfg: OSSConfig{
				Endpoint: "oss-cn-hangzhou.aliyuncs.com", Bucket: "fw", Prefix: "ota/",
				AccessKey: "ak", SecretKey: "sk", UseSSL: true, Expires: time.Hour,
			}}).presign("app.bin"),
			want: []string{"https://fw.oss-cn-hangzhou.aliyuncs.com/ota/app.bin?", "OSSAccessKeyId=ak", "Signature="},
		},
		{
			name: "cos",
			url: (&cosFetcher{cfg: COSConfig{
				BaseConfig: base, Bucket: "fw", Region: "ap-guangzhou",
				SecretID: "ak", SecretKey: "sk", Prefix: "ota/",
			}}).presign("app.bin"),
			want: []string{"https://fw.cos.ap-guangzhou.myqcloud.com/ota/app.bin?", "q-sign-algorithm=sha1", "q-ak=ak", "q-signature="},
		},
		{
			name: "obs",
			url: (&obsFetcher{cfg: OBSConfig{
				BaseConfig: base, Endpoint: "obs.cn-north-4.myhuaweicloud.com",
				Bucket: "fw", AccessKey: "ak", SecretKey: "sk", Prefix: "ota/",
			}}).presign("app.bin"),
			want: []string{"https://fw.obs.cn-north-4.myhuaweicloud.com/ota/app.bin?", "AWSAccessKeyId=ak", "Signature="},
		},
		{
			name: "kodo",
			url: (&kodoFetcher{cfg: KodoConfig{
				BaseConfig: base, Domain: "cdn.example.com",
				AccessKey: "ak", SecretKey: "sk", Prefix: "ota/",
			}}).presign("app.bin"),
			want: []string{"https://cdn.example.com/ota/app.bin?", "e=", "token=ak%3A"},
		},
		{
			name: "s3",
			url: (&s3Fetcher{cfg: S3Config{
				BaseConfig: base, Endpoint: "s3.amazonaws.com", Bucket: "fw",
				Region: "us-east-1", AccessKey: "ak", SecretKey: "sk", Prefix: "ota/",
			}}).presign("app.bin"),
			want: []string{"https://fw.s3.amazonaws.com/ota/app.bin?", "X-Amz-Algorithm=AWS4-HMAC-SHA256", "X-Amz-Signature="},
		},
	}

	for _, c := range cases {
		for _, w := range c.want {
			if !strings.Contains(c.url, w) {
				t.Fatalf("%s: URL 缺少 %q: %s", c.name, w, c.url)
			}
		}
	}
}

// TestFactoryDefaults：Driver 为空时走 http，未知驱动报错。
func TestFactoryDefaults(t *testing.T) {
	if _, err := New(Config{Driver: ""}); err == nil {
		t.Fatal("空 http base 应报错")
	}
	if _, err := New(Config{Driver: "nope"}); err == nil {
		t.Fatal("未知驱动应报错")
	}
}

// TestPreSignStable：同一配置两次签名仍可用（不 panic、非空）。
func TestPreSignStable(t *testing.T) {
	f := &cosFetcher{cfg: COSConfig{
		BaseConfig: BaseConfig{UseSSL: true, Expires: time.Minute},
		Bucket:     "fw", Region: "ap-guangzhou", SecretID: "ak", SecretKey: "sk",
	}}
	if a, b := f.presign("x"), f.presign("x"); a == "" || b == "" {
		t.Fatal("签名为空")
	}
}
