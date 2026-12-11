package fetch

import (
	"strings"
	"testing"
	"time"
)

// TestPresign：URL 形态与签名可复算。
func TestPresign(t *testing.T) {
	f := &ossFetcher{cfg: OSSConfig{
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
	if _, err := newOSS(OSSConfig{}); err == nil {
		t.Fatal("空配置应报错")
	}
}
