package store

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
)

const archiveExt = ".tar.zst"

// objectPath 只把完整升级包放到缓存根目录，文件名只由缓存键的哈希决定。
func objectPath(dir, key, ext string) string {
	sum := sha256.Sum256([]byte(key))
	name := hex.EncodeToString(sum[:]) + ext
	if ext == archiveExt {
		return filepath.Join(dir, name)
	}
	return filepath.Join(dir, "objects", name)
}
