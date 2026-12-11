package kodo

import (
	"strings"
	"testing"
	"time"

	"github.com/lucas-sw/prism/pkg/httpproxy/origin"
)

func TestPresign(t *testing.T) {
	f := &Fetcher{cfg: Config{
		BaseConfig: origin.BaseConfig{UseSSL: true, Expires: time.Hour},
		Domain:     "cdn.example.com", AccessKey: "ak", SecretKey: "sk", Prefix: "ota/",
	}}
	u := f.presign("app.bin")
	for _, want := range []string{"https://cdn.example.com/ota/app.bin?", "e=", "token=ak%3A"} {
		if !strings.Contains(u, want) {
			t.Fatalf("缺少 %q: %s", want, u)
		}
	}
}
