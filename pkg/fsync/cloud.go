package fsync

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
)

// ObjectStore selects a virtual-hosted S3-compatible HTTPS target.
type ObjectStore struct {
	Provider               string // oss, obs or qiniu
	Region, Bucket, Prefix string
	AccessKey, SecretKey   string
}

var label = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,61}[a-z0-9]$")

func (o ObjectStore) endpoint() (string, error) {
	if !label.MatchString(o.Region) || !label.MatchString(o.Bucket) || len(o.Bucket) < 3 || o.AccessKey == "" || o.SecretKey == "" {
		return "", errors.New("fsync: expected region, DNS bucket label and credentials")
	}
	var domain string
	switch o.Provider {
	case "oss":
		domain = "s3.oss-" + o.Region + ".aliyuncs.com"
	case "obs":
		domain = "obs." + o.Region + ".myhuaweicloud.com"
	case "qiniu":
		domain = "s3." + o.Region + ".qiniucs.com"
	default:
		return "", errors.New("fsync: unsupported provider")
	}
	base := "https://" + o.Bucket + "." + domain
	if prefix := strings.Trim(o.Prefix, "/"); prefix != "" {
		if !safe(prefix) {
			return "", errors.New("fsync: invalid prefix")
		}
		base += "/" + escapeKey(prefix)
	}
	return base, nil
}

// SigV4 requires percent encoding even for '+' and ':' in path segments.
func escapeKey(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = strings.ReplaceAll(url.QueryEscape(p), "+", "%20")
	}
	return strings.Join(parts, "/")
}

func (o ObjectStore) sign(req *http.Request, digest string) error {
	if o.Provider == "obs" {
		digest = "UNSIGNED-PAYLOAD"
	}
	req.Header.Set("X-Amz-Content-Sha256", digest)
	creds := aws.Credentials{AccessKeyID: o.AccessKey, SecretAccessKey: o.SecretKey}
	return v4.NewSigner().SignHTTP(req.Context(), creds, req, digest, "s3", o.Region, time.Now().UTC(), func(opt *v4.SignerOptions) { opt.DisableURIPathEscaping = true })
}
