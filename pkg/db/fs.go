package db

import "os"

// mkdirAll 保证数据库文件父目录存在。
func mkdirAll(dir string) error { return os.MkdirAll(dir, 0o755) }
