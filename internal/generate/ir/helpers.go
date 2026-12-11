package ir

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func normalizeBind(b string) string {
	return Snake(strings.TrimSpace(b))
}

// methodName 由报文名推导方法名：去掉 Req 后缀，其余原样。
//
// 这是「方法名与报文名 1:1」的唯一实现，不允许契约覆盖。
func methodName(req string) string {
	return strings.TrimSuffix(req, "Req")
}

// checkConflicts 校验工程级冲突：同 scheme + 同地址只能有一个 server。

func readModule(root string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", fmt.Errorf("[ir:module] 读取 go.mod 失败: %w -> Hint: 在工程根执行 prism init", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module ")), nil
		}
	}
	return "", fmt.Errorf("[ir:module] go.mod 缺少 module 声明")
}

// defaultName 由文件名推导服务名：device.server.toml → device_server。
func defaultName(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), ".toml")
	base = strings.ReplaceAll(base, "-", "_")
	return strings.ReplaceAll(base, ".", "_")
}

// splitScheme 拆分 scheme://addr，缺省 tcp。
func splitScheme(raw string) (string, string) {
	if i := strings.Index(raw, "://"); i > 0 {
		return strings.ToLower(raw[:i]), raw[i+3:]
	}
	return "tcp", raw
}

// parseDur 解析时长字符串，空串用默认值。
func parseDur(s string, def time.Duration) (time.Duration, error) {
	if s == "" {
		return def, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("%q 不是合法时长: %w", s, err)
	}
	return d, nil
}

// toUint 把 TOML 数值转成无符号整数。
func toUint(v any) (uint32, bool) {
	switch n := v.(type) {
	case string:
	case int64:
		if n < 0 || n > 0xFFFFFFFF {
			return 0, false
		}
		return uint32(n), true
	case int:
		if n < 0 {
			return 0, false
		}
		return uint32(n), true
	case float64:
		if n < 0 || n != float64(uint32(n)) {
			return 0, false
		}
		return uint32(n), true
	}
	return 0, false
}

// isIdent 判断是否是合法 Go 标识符。
func isIdent(s string) bool {
	if s == "" || s == "_" {
		return false
	}
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '_':
		case r >= '0' && r <= '9':
			if i == 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}
