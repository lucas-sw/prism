package engine

import (
	"context"

	"github.com/lucas-sw/prism/pkg/assembly"
	"github.com/lucas-sw/prism/pkg/interaction"
	"github.com/lucas-sw/prism/pkg/session"
	"google.golang.org/protobuf/proto"
)

// Adapter 由具体的协议项目实现，把「消息名 → 发送」这层类型化能力交给引擎。
// 引擎本身不 import 任何生成包，因此可复用于任意协议。
type Adapter interface {
	// Name 返回协议名，如 "ogcp"。
	Name() string

	// Commands 返回全部命令的元数据，供 UI 展示与校验。
	Commands() []Command

	// ServerProtocol / ClientProtocol 返回生成物的 Protocol 实现。
	ServerProtocol() assembly.Protocol
	ClientProtocol() assembly.Protocol

	// ServerSetup / ClientSetup 返回生成物的 RegisterSeq 之类钩子。
	ServerSetup() func(*session.Peer)
	ClientSetup() func(*session.Peer)

	// BindKey 从登录请求提取身份。
	BindKey(proto.Message) string
	// LoginCmd 是登录命令号（无则 0）。
	LoginCmd() uint32

	// NewMessage 按命令号构造空消息。
	NewMessage(cmd uint32) proto.Message

	// ServerHandlers 返回服务端的入站处理表（含全部命令的默认实现）。
	ServerHandlers() map[uint32]interaction.Handler
	// ClientHandlers 返回客户端的入站处理表。
	ClientHandlers() map[uint32]interaction.Handler

	// ClientCall 在客户端侧发一条请求；有应答则等待。
	ClientCall(ctx context.Context, rt *assembly.Runtime, cmd uint32, req proto.Message) error
	// ServerCall 在服务端侧发一条请求；有应答则等待。
	ServerCall(ctx context.Context, rt *assembly.Runtime, peer *session.Peer, cmd uint32, req proto.Message) error

	// Tasks 返回需要挂载的周期任务（可为空）。
	ServerTasks() []interaction.Task
	ClientTasks() []interaction.Task
}

// Command 是命令的元数据。
type Command struct {
	Code      uint32 `json:"code"`
	Group     string `json:"group"`
	Name      string `json:"name"`
	Initiator string `json:"initiator"`
	HasReply  bool   `json:"has_reply"`
	Periodic  string `json:"periodic"`
	SeqField  string `json:"seq_field"`
	BindField string `json:"bind_field"`
}
