package server

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ParseRange 解析单段 Range；不合法返回错误（调用方回 416）。
func ParseRange(h string, size int64) (start, end int64, err error) {
	const p = "bytes="
	if !strings.HasPrefix(h, p) {
		return 0, 0, errors.New("httpproxy: range unit must be bytes")
	}
	spec := strings.TrimSpace(strings.TrimPrefix(h, p))
	if strings.Contains(spec, ",") {
		return 0, 0, errors.New("httpproxy: multi-range is not supported")
	}
	a, b, ok := strings.Cut(spec, "-")
	if !ok {
		return 0, 0, errors.New("httpproxy: malformed range")
	}
	if a == "" {
		n, err := strconv.ParseInt(b, 10, 64)
		if err != nil || n <= 0 {
			return 0, 0, errors.New("httpproxy: invalid suffix range")
		}
		if n > size {
			n = size
		}
		return size - n, size - 1, nil
	}
	start, err = strconv.ParseInt(a, 10, 64)
	if err != nil || start < 0 || start >= size {
		return 0, 0, errors.New("httpproxy: invalid range start")
	}
	end = size - 1
	if b != "" {
		end, err = strconv.ParseInt(b, 10, 64)
		if err != nil || end < start {
			return 0, 0, errors.New("httpproxy: invalid range end")
		}
		if end > size-1 {
			end = size - 1
		}
	}
	return start, end, nil
}

// ContentRange 生成 "bytes s-e/total"。
func ContentRange(start, end, total int64) string {
	return fmt.Sprintf("bytes %d-%d/%d", start, end, total)
}
