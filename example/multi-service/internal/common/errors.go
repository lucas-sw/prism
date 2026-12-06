package common

import "errors"

// 全局错误（按需增删）。
var (
	// ErrNotFound 表示目标不存在。
	ErrNotFound = errors.New("common: not found")

	// ErrConflict 表示状态冲突。
	ErrConflict = errors.New("common: conflict")
)
