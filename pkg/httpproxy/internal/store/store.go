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
	"time"
)

// Meta 是一个缓存对象的元数据。
type Meta struct {
	Key   string    `json:"key"`
	Size  int64     `json:"size"`
	ETag  string    `json:"etag,omitempty"`
	MTime time.Time `json:"mtime"`
	ATime time.Time `json:"atime"`
}

// Part 是打开后的 .part。
type Part struct {
	File *os.File
	Size int64 // 打开时的真实大小（续传起点）
}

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

// ObjectPath 返回某个 key 的文件路径。
func (d *Disk) ObjectPath(key, ext string) string { return objectPath(d.dir, key, ext) }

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

// Commit 落盘：fsync → rename → 写 meta。
func (d *Disk) Commit(key string, size int64, etag string) error {
	part := objectPath(d.dir, key, ".part")
	bin := objectPath(d.dir, key, ".bin")

	f, err := os.OpenFile(part, os.O_RDWR, 0o644)
	if err != nil {
		return fmt.Errorf("httpproxy: open .part: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("httpproxy: fsync: %w", err)
	}
	f.Close()

	if err := os.Rename(part, bin); err != nil {
		return fmt.Errorf("httpproxy: rename: %w", err)
	}
	now := time.Now()
	return d.WriteMeta(key, Meta{Key: key, Size: size, ETag: etag, MTime: now, ATime: now})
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
		if err := json.Unmarshal(buf, &m); err == nil && m.Key != "" {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// Touch 刷新访问时间（淘汰按 atime）。
func (d *Disk) Touch(key string) error {
	now := time.Now()
	return os.Chtimes(objectPath(d.dir, key, ".bin"), now, now)
}

// Sweep 按 mtime 从旧到新删除，直到总大小不超过 max。返回释放字节数。
func (d *Disk) Sweep(max int64) (int64, error) {
	if max <= 0 {
		return 0, nil
	}
	dir := filepath.Join(d.dir, "objects")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	type item struct {
		path string
		size int64
		mod  time.Time
	}
	var bins []item
	var total int64
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".bin" {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		bins = append(bins, item{filepath.Join(dir, e.Name()), info.Size(), info.ModTime()})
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
		if err := os.Remove(b.path); err != nil {
			continue
		}
		total -= b.size
		freed += b.size
	}
	return freed, nil
}
