package main

import (
	"bytes"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
)

// writeIfChanged 写入生成物：内容一致则跳过（不改 mtime）；Go 源码统一 gofmt。
func writeIfChanged(path string, data []byte) error {
	out, err := formatSource(path, data)
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, out) {
		return nil
	}
	return writeFile(path, out)
}

// writeIfMissing 写入脚手架文件：已存在则跳过，绝不覆盖用户修改。
func writeIfMissing(path string, data []byte) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	out, err := formatSource(path, data)
	if err != nil {
		return err
	}
	return writeFile(path, out)
}

// formatSource 对 .go 文件执行 gofmt。
func formatSource(path string, data []byte) ([]byte, error) {
	if filepath.Ext(path) != ".go" {
		return data, nil
	}
	out, err := format.Source(data)
	if err != nil {
		return nil, fmt.Errorf("gofmt %s: %w", path, err)
	}
	return out, nil
}

// writeFile 写文件并确保父目录存在。
func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
