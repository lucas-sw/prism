package interaction

import "time"

// CommandMeta 描述一条命令在协议中的性质，供观测层标注。
type CommandMeta struct {
	Group    string
	NoReply  bool
	IsReply  bool
	ReplyOf  uint32
	Periodic time.Duration
}
