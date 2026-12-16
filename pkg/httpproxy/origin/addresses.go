package origin

import (
	"fmt"
	"net/url"
	"strings"
)

// Address 把请求前缀与真实回源根目录绑定。空前缀表示旧的单地址模式。
type Address struct {
	Prefix string
	url.URL
}

// ParseAddresses 校验并规范化地址，生成器和运行时使用相同规则。
func ParseAddresses(values []string, signed bool) ([]Address, error) {
	if len(values) == 0 {
		return nil, fmt.Errorf("httpproxy: empty address list")
	}
	out := make([]Address, len(values))
	seen := make(map[string]bool)
	for i, value := range values {
		prefix := ""
		if !strings.HasPrefix(value, "https://") && !strings.HasPrefix(value, "http://") {
			var ok bool
			prefix, value, ok = strings.Cut(value, "=")
			if !ok || prefix == "" || prefix == "." || strings.Contains(prefix, "..") || strings.ContainsAny(prefix, "/\\?#%: \t\n\r\x00") {
				return nil, fmt.Errorf("httpproxy: invalid prefix at index %d", i)
			}
		}
		u, err := url.Parse(value)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(u.Path, "..") {
			return nil, fmt.Errorf("httpproxy: invalid base URL at index %d", i)
		}
		if signed {
			bucket, endpoint, ok := strings.Cut(u.Hostname(), ".")
			if !ok || bucket == "" || endpoint == "" || u.Scheme != "https" || u.Port() != "" {
				return nil, fmt.Errorf("httpproxy: expected https://bucket.endpoint at index %d", i)
			}
		}
		u.Host = strings.ToLower(u.Host)
		u.Path = strings.TrimRight(u.Path, "/")
		u.RawPath = ""
		if prefix == "" && len(values) > 1 {
			prefix, _, _ = strings.Cut(u.Hostname(), ".")
		}
		if seen[prefix] {
			return nil, fmt.Errorf("httpproxy: duplicate prefix %q", prefix)
		}
		seen[prefix] = true
		out[i] = Address{Prefix: prefix, URL: *u}
	}
	return out, nil
}
