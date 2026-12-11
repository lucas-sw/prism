package cos

import (
	"strings"
	"testing"
	"time"

	"github.com/lucas-sw/prism/pkg/httpproxy/origin"
)

func TestPresign(t *testing.T) {
	f := &Fetcher{cfg: Config{
		BaseConfig: origin.BaseConfig{UseSSL: true, Expires: time.Hour},
		Bucket:     "fw", Region: "ap-guangzhou", SecretID: "ak", SecretKey: "sk", Prefix: "ota/",
	}}
	u := f.presign("app.bin")
	for _, want := range []string{"https://fw.cos.ap-guangzhou.myqcloud.com/ota/app.bin?", "q-sign-algorithm=sha1", "q-ak=ak", "q-signature="} {
		if !strings.Contains(u, want) {
			t.Fatalf("缺少 %q: %s", want, u)
		}
	}
}
