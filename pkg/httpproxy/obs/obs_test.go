package obs

import (
	"strings"
	"testing"
	"time"

	"github.com/lucas-sw/prism/pkg/httpproxy/origin"
)

func TestPresign(t *testing.T) {
	f := &Fetcher{cfg: Config{
		BaseConfig: origin.BaseConfig{UseSSL: true, Expires: time.Hour},
		Endpoint:   "obs.cn-north-4.myhuaweicloud.com", Bucket: "fw", AccessKey: "ak", SecretKey: "sk", Prefix: "ota/",
	}}
	u := f.presign("app.bin")
	for _, want := range []string{"https://fw.obs.cn-north-4.myhuaweicloud.com/ota/app.bin?", "AWSAccessKeyId=ak", "Signature="} {
		if !strings.Contains(u, want) {
			t.Fatalf("缺少 %q: %s", want, u)
		}
	}
}
