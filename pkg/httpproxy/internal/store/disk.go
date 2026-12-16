// Package store 负责缓存文件的磁盘布局与元数据。
//
// 不依赖任何同工程包。
package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/lucas-sw/prism/pkg/httpproxy/contract"
)

// Meta / Part 的公共契约在 contract 包；这里保留别名。
type Meta = contract.Meta
type Part = contract.Part

var _ contract.Store = (*Disk)(nil)

// Disk 是磁盘实现。
type Disk struct {
	dir string
}

// New 创建缓存目录。
func New(dir string) (*Disk, error) {
	for _, sub := range []string{"objects", "tmp"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return nil, fmt.Errorf("httpproxy: create cache dir: %w", err)
		}
	}
	return &Disk{dir: dir}, nil
}

// ObjectPath 在读取完整升级包时核对根目录文件的归属，兼容旧版 objects/*.bin。
func (d *Disk) ObjectPath(key, ext string) string {
	if ext != ".bin" || !strings.HasSuffix(key, archiveExt) {
		return objectPath(d.dir, key, ext)
	}
	m, ok, err := d.Meta(key)
	if err != nil || !ok || m.Key != key {
		return objectPath(d.dir, key, ext)
	}
	path, _ := d.cached(m)
	return path
}

// cached 只认可与元数据一致的完整包，跳过符号链接和被替换的文件。
func (d *Disk) cached(m Meta) (string, os.FileInfo) {
	if strings.HasSuffix(m.Key, archiveExt) {
		path := objectPath(d.dir, m.Key, archiveExt)
		st, err := os.Lstat(path)
		if err == nil && st.Mode().IsRegular() && st.Size() == m.Size && st.ModTime().Equal(m.MTime) {
			return path, st
		}
	}
	path := objectPath(d.dir, m.Key, ".bin")
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() != m.Size {
		return path, nil
	}
	return path, st
}

// OpenPart 打开（或创建）.part，返回真实大小。
func (d *Disk) OpenPart(key string) (Part, error) {
	f, err := os.OpenFile(objectPath(d.dir, key, ".part"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return Part{}, fmt.Errorf("httpproxy: open .part: %w", err)
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return Part{}, err
	}
	return Part{File: f, Size: st.Size()}, nil
}

// TruncatePart 把 .part 归零。
func (d *Disk) TruncatePart(key string) error {
	f, err := os.OpenFile(objectPath(d.dir, key, ".part"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Truncate(0)
}

// Commit 同步完整下载，升级包发布到根目录，其他对象仍在 objects 中。
func (d *Disk) Commit(key string, size int64, etag string) error {
	part := objectPath(d.dir, key, ".part")

	f, err := os.OpenFile(part, os.O_RDWR, 0o644)
	if err != nil {
		return fmt.Errorf("httpproxy: open .part: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("httpproxy: fsync: %w", err)
	}
	st, err := f.Stat()
	f.Close()
	if err != nil {
		return err
	}
	if st.Size() != size {
		return fmt.Errorf("httpproxy: incomplete part got %d bytes expected %d", st.Size(), size)
	}
	m := Meta{Key: key, Size: size, ETag: etag, MTime: st.ModTime(), ATime: time.Now()}
	if !strings.HasSuffix(key, archiveExt) {
		if err := os.Rename(part, objectPath(d.dir, key, ".bin")); err != nil {
			return fmt.Errorf("httpproxy: rename: %w", err)
		}
		return d.WriteMeta(key, m)
	}

	// 同一文件系统内原子发布，已有同名文件时不能覆盖用户放入的包。
	path := objectPath(d.dir, key, archiveExt)
	if err := os.Link(part, path); err != nil {
		if current, statErr := os.Lstat(path); statErr != nil || !os.SameFile(st, current) {
			return fmt.Errorf("httpproxy: publish archive: %w", err)
		}
	}
	if err := d.WriteMeta(key, m); err != nil {
		if current, statErr := os.Lstat(path); statErr == nil && os.SameFile(st, current) {
			_ = os.Remove(path)
		}
		return err
	}
	return os.Remove(part)
}

// Discard 删除未完成的 .part。
func (d *Disk) Discard(key string) error {
	return os.Remove(objectPath(d.dir, key, ".part"))
}

// Meta 读取元数据。
func (d *Disk) Meta(key string) (Meta, bool, error) {
	buf, err := os.ReadFile(objectPath(d.dir, key, ".meta"))
	if err != nil {
		if os.IsNotExist(err) {
			return Meta{}, false, nil
		}
		return Meta{}, false, err
	}
	var m Meta
	if err := json.Unmarshal(buf, &m); err != nil {
		return Meta{}, false, err
	}
	return m, true, nil
}

// WriteMeta 写元数据（临时文件 + rename）。
func (d *Disk) WriteMeta(key string, m Meta) error {
	buf, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp := objectPath(d.dir, key, ".meta.tmp")
	if err := os.WriteFile(tmp, buf, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, objectPath(d.dir, key, ".meta"))
}

// List 返回全部已缓存对象的元数据（按 key 排序）。
func (d *Disk) List() ([]Meta, error) {
	entries, err := os.ReadDir(filepath.Join(d.dir, "objects"))
	if err != nil {
		return nil, err
	}
	var out []Meta
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".meta" {
			continue
		}
		buf, err := os.ReadFile(filepath.Join(d.dir, "objects", e.Name()))
		if err != nil {
			continue
		}
		var m Meta
		if err := json.Unmarshal(buf, &m); err != nil || m.Key == "" || e.Name() != filepath.Base(objectPath(d.dir, m.Key, ".meta")) {
			continue
		}
		if _, st := d.cached(m); st == nil {
			continue
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// Touch 刷新访问时间，根目录中完整包的修改时间保留用于归属校验。
func (d *Disk) Touch(key string) error {
	now := time.Now()
	if strings.HasSuffix(key, archiveExt) {
		m, ok, err := d.Meta(key)
		if err != nil {
			return err
		}
		if !ok || m.Key != key {
			return os.Chtimes(objectPath(d.dir, key, ".bin"), now, now)
		}
		path, _ := d.cached(m)
		if strings.HasSuffix(path, archiveExt) {
			m.ATime = now
			return d.WriteMeta(key, m)
		}
	}
	return os.Chtimes(objectPath(d.dir, key, ".bin"), now, now)
}

// Sweep 按访问时间淘汰已登记的完整包和普通对象，不遍历缓存根目录。
func (d *Disk) Sweep(max int64) (int64, error) {
	if max <= 0 {
		return 0, nil
	}
	list, err := d.List()
	if err != nil {
		return 0, err
	}
	type item struct {
		path string
		meta string
		info os.FileInfo
		mod  time.Time
	}
	var bins []item
	var total int64
	for _, m := range list {
		path, info := d.cached(m)
		if info == nil {
			continue
		}
		mod := info.ModTime()
		if strings.HasSuffix(path, archiveExt) {
			mod = m.ATime
		}
		bins = append(bins, item{path: path, meta: objectPath(d.dir, m.Key, ".meta"), info: info, mod: mod})
		total += info.Size()
	}
	if total <= max {
		return 0, nil
	}
	sort.Slice(bins, func(i, j int) bool { return bins[i].mod.Before(bins[j].mod) })
	var freed int64
	for _, b := range bins {
		if total <= max {
			break
		}
		if current, err := os.Lstat(b.path); err != nil || !os.SameFile(b.info, current) {
			continue
		}
		if err := os.Remove(b.path); err != nil {
			continue
		}
		_ = os.Remove(b.meta)
		total -= b.info.Size()
		freed += b.info.Size()
	}
	return freed, nil
}
