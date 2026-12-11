package contract

import (
	"os"
	"time"
)

// Part 是 .part 的打开结果。
type Part struct {
	File *os.File
	Size int64 // 已写入大小，续传起点
}

// Meta 是缓存对象元数据。
type Meta struct {
	Key   string
	Size  int64
	ETag  string
	MTime time.Time
	ATime time.Time
}

// Store 是缓存存储。
type Store interface {
	OpenPart(key string) (Part, error)
	TruncatePart(key string) error
	Commit(key string, size int64, etag string) error
	Discard(key string) error
	Meta(key string) (Meta, bool, error)
	ObjectPath(key, ext string) string
	List() ([]Meta, error)
	Touch(key string) error
	Sweep(max int64) (int64, error)
}
