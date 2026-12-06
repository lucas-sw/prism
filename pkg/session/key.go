package session

import "errors"

var (
	// ErrReservedKey 表示身份键非法（空或保留）。
	ErrReservedKey = errors.New("prism/session: reserved or empty identity")
	// ErrKeyInUse 表示该身份已被活跃连接占用。
	ErrKeyInUse = errors.New("prism/session: identity already bound")
)
