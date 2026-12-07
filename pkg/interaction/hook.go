package interaction

import (
	"time"

	"google.golang.org/protobuf/proto"
)

// Event 是一次收发事件的观测快照。
// Event 是一次「消息级」收发的观测快照。
//
// 不含关联号：seq 是连接内的多路复用令牌，由 L3 分配、只在该连接上有意义，
// 跨连接不可比较，因此不属于消息层的事件。
type Event struct {
	Dir      string // in | out
	Cmd      uint32
	ClientID string
	Msg      string
	Body     proto.Message // 请求/应答消息体，可为 nil
	Dur      time.Duration
	Err      error
}

// Hook 是唯一的观测钩子：框架不内置 metrics/limiter，由 L7 决定怎么用。
type Hook interface {
	OnFrame(Event)
}

// NopHook 是空实现。
type NopHook struct{}

// OnFrame 实现 Hook。
func (NopHook) OnFrame(Event) {}
