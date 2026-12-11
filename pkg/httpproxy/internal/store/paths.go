package store

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
)

// objectPath 返回 objects/<sha256(key)><ext>。
func objectPath(dir, key, ext string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(dir, "objects", hex.EncodeToString(sum[:])+ext)
}
