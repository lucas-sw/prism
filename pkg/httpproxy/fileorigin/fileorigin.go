// Package fileorigin 是本地目录（U 盘 / 挂载盘）驱动。
package fileorigin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/lucas-sw/prism/pkg/httpproxy/contract"
	"github.com/lucas-sw/prism/pkg/httpproxy/origin"
)

// Config 是本地目录（U 盘 / 挂载盘）驱动配置。
//
// 语义：把 Root 下的文件当作上游，复制进本地缓存；
// 一旦落盘完成，源盘可以拔掉，后续请求由缓存提供。
type Config struct {
	origin.BaseConfig
	Root string // 挂载目录，如 /mnt/usb/ota
}

// Fetcher 从本地目录读取文件。
type Fetcher struct {
	cfg Config
}

var _ contract.Fetcher = (*Fetcher)(nil)
var _ contract.Rooted = (*Fetcher)(nil)

// New 创建本地目录驱动。
func New(cfg Config) (*Fetcher, error) {
	cfg.SetDefaults()
	if cfg.Root == "" {
		return nil, fmt.Errorf("httpproxy: file driver requires root")
	}
	st, err := os.Stat(cfg.Root)
	if err != nil || !st.IsDir() {
		return nil, fmt.Errorf("httpproxy: file root %q is not a directory", cfg.Root)
	}
	return &Fetcher{cfg: cfg}, nil
}

// Open 实现 Fetcher：按 offset 定位后返回文件句柄。
func (f *Fetcher) Open(ctx context.Context, key string, offset int64) (*contract.Object, error) {
	full, err := safeJoin(f.cfg.Root, key)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", contract.ErrNotFound, key)
		}
		return nil, fmt.Errorf("%w: %v", contract.ErrForbidden, err)
	}
	st, err := os.Stat(full)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("%w: %s", contract.ErrNotFound, key)
		}
		return nil, fmt.Errorf("%w: %v", contract.ErrTransient, err)
	}
	if st.IsDir() {
		return nil, fmt.Errorf("%w: %s is a directory", contract.ErrNotFound, key)
	}

	file, err := os.Open(full)
	if err != nil {
		if os.IsPermission(err) {
			return nil, fmt.Errorf("%w: %s", contract.ErrForbidden, key)
		}
		return nil, fmt.Errorf("%w: %v", contract.ErrTransient, err)
	}
	if offset > 0 {
		if _, err := file.Seek(offset, io.SeekStart); err != nil {
			file.Close()
			return nil, fmt.Errorf("%w: seek: %v", contract.ErrTransient, err)
		}
		if offset > st.Size() {
			file.Close()
			return nil, fmt.Errorf("%w: offset beyond file", contract.ErrNotFound)
		}
	}
	return &contract.Object{
		Body:    file,
		Size:    st.Size(),
		Start:   offset,
		ETag:    fmt.Sprintf(`"%x-%x"`, st.Size(), st.ModTime().UnixNano()),
		ModTime: st.ModTime(),
	}, nil
}

// Root 返回挂载目录（供文件浏览器列目录）。
func (f *Fetcher) Root() string { return f.cfg.Root }

// Close 实现 Fetcher（无连接可释放）。
func (f *Fetcher) Close() error { return nil }

// safeJoin 防路径穿越与符号链接逃逸。
func safeJoin(root, rel string) (string, error) {
	clean := filepath.Clean("/" + rel)
	if strings.HasPrefix(clean, "/..") {
		return "", fmt.Errorf("path escapes root")
	}
	full := filepath.Join(root, clean)
	real, err := filepath.EvalSymlinks(full)
	if err != nil {
		return "", err
	}
	rootReal, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	if real != rootReal && !strings.HasPrefix(real, rootReal+string(os.PathSeparator)) {
		return "", fmt.Errorf("path escapes root")
	}
	return real, nil
}
