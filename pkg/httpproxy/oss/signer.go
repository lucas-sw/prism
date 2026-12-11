package oss

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// presign 生成 OSS V1 预签名 GET URL。
func (f *Fetcher) presign(key string) string {
	scheme := "https"
	if !f.cfg.UseSSL {
		scheme = "http"
	}
	object := f.cfg.Prefix + strings.TrimLeft(key, "/")
	expires := time.Now().Add(f.cfg.Expires).Unix()

	resource := "/" + f.cfg.Bucket + "/" + object
	stringToSign := "GET\n\n\n" + strconv.FormatInt(expires, 10) + "\n" + resource
	mac := hmac.New(sha1.New, []byte(f.cfg.SecretKey))
	mac.Write([]byte(stringToSign))
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	q := url.Values{}
	q.Set("OSSAccessKeyId", f.cfg.AccessKey)
	q.Set("Expires", strconv.FormatInt(expires, 10))
	q.Set("Signature", sig)

	return fmt.Sprintf("%s://%s.%s/%s?%s", scheme, f.cfg.Bucket, f.cfg.Endpoint, object, q.Encode())
}
