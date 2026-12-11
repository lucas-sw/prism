package s3

import (
	"strings"
	"testing"
	"time"

	"github.com/lucas-sw/prism/pkg/httpproxy/origin"
)

func TestPresign(t *testing.T) {
	f := &Fetcher{cfg: Config{
		BaseConfig: origin.BaseConfig{UseSSL: true, Expires: time.Hour},
		Endpoint:   "s3.amazonaws.com", Bucket: "fw", Region: "us-east-1", AccessKey: "ak", SecretKey: "sk", Prefix: "ota/",
	}}
	u := f.presign("app.bin")
	for _, want := range []string{"https://fw.s3.amazonaws.com/ota/app.bin?", "X-Amz-Algorithm=AWS4-HMAC-SHA256", "X-Amz-Signature="} {
		if !strings.Contains(u, want) {
			t.Fatalf("缺少 %q: %s", want, u)
		}
	}
}
