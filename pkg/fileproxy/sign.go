package fileproxy

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// 本文件负责「怎么带着凭证去 OSS 拉文件」：
//   - AK/SK 签名（阿里云 OSS V1 或 S3 兼容 V4）；
//   - TLS 客户端证书 / 自建 CA：直接从配置变量的 PEM 内容构造，不读 certs 目录。
//
// 红线：敏感材料只在内存里存在，不落盘、不写日志。

// SignMode 是 OSS 请求的签名方式。
type SignMode string

const (
	// SignNone 不签名（公开桶或网关自行鉴权）。
	SignNone SignMode = ""
	// SignV1 阿里云 OSS V1 签名（Authorization: OSS <AK>:<Base64(HMAC-SHA1)>）。
	SignV1 SignMode = "v1"
	// SignV4 S3 兼容 V4 签名（Authorization: AWS4-HMAC-SHA256 ...），MinIO 等适用。
	SignV4 SignMode = "v4"
)

// tlsConfig 用配置里的 PEM 内容构造 TLS 配置；全部为空时返回 nil（走系统默认）。
//
// 支持三种输入：
//   - clientCert / clientKey：双向认证的客户端证书与私钥（PEM）
//   - caPEM：自建 OSS / 网关的 CA 证书（PEM，可多条）
//
// 只给 caPEM 时追加到系统根证书之后，不影响访问公网 HTTPS。
func tlsConfig(caPEM, clientCertPEM, clientKeyPEM string) (*tls.Config, error) {
	ca := strings.TrimSpace(caPEM)
	cert := strings.TrimSpace(clientCertPEM)
	key := strings.TrimSpace(clientKeyPEM)
	if ca == "" && cert == "" && key == "" {
		return nil, nil
	}

	cfg := &tls.Config{MinVersion: tls.VersionTLS12}

	if cert != "" || key != "" {
		if cert == "" || key == "" {
			return nil, errors.New("fileproxy: oss_tls_cert 与 oss_tls_key 必须成对提供")
		}
		pair, err := tls.X509KeyPair([]byte(cert), []byte(key))
		if err != nil {
			return nil, fmt.Errorf("fileproxy: 加载客户端证书失败: %w", err)
		}
		cfg.Certificates = []tls.Certificate{pair}
	}

	if ca != "" {
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM([]byte(ca)) {
			return nil, errors.New("fileproxy: oss_tls_ca 不是合法的 PEM 证书")
		}
		cfg.RootCAs = pool
	}
	return cfg, nil
}

// newTransport 构造访问 OSS 的 Transport。
func newTransport(cfg *tls.Config) *http.Transport {
	return &http.Transport{
		TLSClientConfig:     cfg,
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     90 * time.Second,
		ForceAttemptHTTP2:   true,
	}
}

// signer 把 AK/SK 签名塞进请求。
type signer struct {
	ak, sk string
	mode   SignMode
	region string
}

// sign 按模式给请求签名；mode 为空或缺少 AK/SK 时原样返回。
func (s signer) sign(req *http.Request) {
	if s.mode == SignNone || s.ak == "" || s.sk == "" {
		return
	}
	switch s.mode {
	case SignV4:
		s.signV4(req)
	default:
		s.signV1(req)
	}
}

// signV1 是阿里云 OSS V1 签名：
//
//	stringToSign = VERB + "\n" + Content-MD5 + "\n" + Content-Type + "\n" + Date + "\n" + CanonicalizedResource
//	Authorization = "OSS " + AccessKeyId + ":" + Base64(HMAC-SHA1(SecretAccessKey, stringToSign))
func (s signer) signV1(req *http.Request) {
	date := time.Now().UTC().Format(http.TimeFormat)
	req.Header.Set("Date", date)

	resource := "/"
	if u := req.URL; u != nil {
		resource += strings.TrimPrefix(u.Path, "/")
		// 子资源参与签名（如 ?versionId=）
		if q := subResources(u.Query()); q != "" {
			resource += "?" + q
		}
	}

	stringToSign := strings.Join([]string{
		req.Method,
		req.Header.Get("Content-MD5"),
		req.Header.Get("Content-Type"),
		date,
		resource,
	}, "\n")

	mac := hmac.New(sha1.New, []byte(s.sk))
	mac.Write([]byte(stringToSign))
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	req.Header.Set("Authorization", "OSS "+s.ak+":"+sig)
}

// signV4 是 S3 兼容 V4 签名（MinIO 等）。
func (s signer) signV4(req *http.Request) {
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	region := s.region
	if region == "" {
		region = "us-east-1"
	}

	payloadHash := sha256Hex(nil)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	req.Header.Set("Host", req.URL.Host)

	canonicalURI := req.URL.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalQuery := canonicalQueryString(req.URL.Query())
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalHeaders := "host:" + req.URL.Host + "\n" +
		"x-amz-content-sha256:" + payloadHash + "\n" +
		"x-amz-date:" + amzDate + "\n"

	canonicalRequest := strings.Join([]string{
		req.Method, canonicalURI, canonicalQuery, canonicalHeaders, signedHeaders, payloadHash,
	}, "\n")

	scope := strings.Join([]string{dateStamp, region, "s3", "aws4_request"}, "/")
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256", amzDate, scope, sha256Hex([]byte(canonicalRequest)),
	}, "\n")

	kDate := hmacSHA256([]byte("AWS4"+s.sk), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))

	req.Header.Set("Authorization", fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		s.ak, scope, signedHeaders, sig))
}

// subResources 返回参与 V1 签名的子资源（按键排序）。
func subResources(q url.Values) string {
	keys := []string{"acl", "uploads", "versionId", "versionid", "delete", "cors", "tagging", "website", "location"}
	var parts []string
	for _, k := range keys {
		if v, ok := q[k]; ok && len(v) > 0 {
			parts = append(parts, k+"="+v[0])
		}
	}
	return strings.Join(parts, "&")
}

// canonicalQueryString 返回 V4 规范查询串（按键排序）。
func canonicalQueryString(q url.Values) string {
	enc := url.Values{}
	for k, vs := range q {
		for _, v := range vs {
			enc.Add(k, v)
		}
	}
	return enc.Encode()
}

// sha256Hex 返回 sha256 的十六进制串。
func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// hmacSHA256 计算 HMAC-SHA256。
func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(data))
	return mac.Sum(nil)
}
