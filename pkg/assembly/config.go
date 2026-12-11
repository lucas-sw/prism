// Package assembly 是 L6 装配层。
//
// 输入是生成器产出的 Config（`app/boot/<svc>/run.go` 里以结构体字面量构造），
// 唯一职责：把生成物 + 业务实现装配成可运行实例。
// 红线：Build 阶段严禁 Listen/Dial。
//
// V0 的 prism.toml 解析（Load/Parse）已随旧布局删除：V1 的契约在
// `proto/<group>/*.toml`，运行参数由生成物直接传入，运行时不再读任何 TOML。
package assembly

import (
	"fmt"
	"time"
)

// Config 是装配输入：由生成物构造，不做任何 IO。
type Config struct {
	Service  ServiceConfig
	Protocol ProtocolConfig
	Log      LogConfig
	// UI 为空表示不暴露观测端点；Addr 非空即启用（见 observe.go）。
	UI UIConfig
}

// ServiceConfig 描述服务身份与端点。
type ServiceConfig struct {
	Name           string
	Role           string // server | client
	Addr           string
	ClientID       string        // 客户端唯一业务身份；服务端留空，由 bind 写入
	Reconnect      string        // 客户端断线重拨间隔的字符串形态（仅用于报错信息）
	ReconnectEvery time.Duration // 客户端断线重拨间隔；0 表示不重拨
}

// ProtocolConfig 描述线格式参数。
type ProtocolConfig struct {
	Framing  string
	Timeout  int // 秒
	Commands int // 仅用于横幅展示
}

// UIConfig 是观测面板的接入配置。
//
// 框架核心不含面板实现，这里只描述「往哪推、由谁关」：
//   - Addr 非空时本进程自己挂一个监听（见 Runtime.Subscribe）；
//   - Addr 为空时完全不产生观测副作用。
type UIConfig struct {
	Enabled bool
	Addr    string
}

// LogConfig 是日志级别。
type LogConfig struct {
	Level string // debug | info | warn | error
}

// Validate 校验必填项与取值范围。
func (c Config) Validate() error {
	if c.Service.Name == "" {
		return fmt.Errorf("prism/assembly: validate: service.name is required")
	}
	switch c.Service.Role {
	case "server", "client":
	default:
		return fmt.Errorf("prism/assembly: validate: service.role must be server or client, got %q", c.Service.Role)
	}
	if c.Service.Addr == "" {
		return fmt.Errorf("prism/assembly: validate: service.addr is required")
	}
	// client 必须以身份上网：session.Dial 会把该值直接作为连接身份，
	// 为空时对端无法绑定，To(clientID) 也永远找不到该 peer（静默失效）。
	if c.Service.Role == "client" && c.Service.ClientID == "" {
		return fmt.Errorf("[assembly:validate] service.client_id is required when role = \"client\" -> Hint: 契约里给这个服务一个 client_id，如 client_id = \"gw-001\"")
	}
	// 空值表示「由协议描述符 Protocol.Framing() 决定」，Build 阶段解析。
	//
	// custom 表示外壳由 Blueprint.Wirer/Framer 显式提供（协议自带帧边界），
	// 此时 Build 不会走按 framing 推导的分支。
	switch c.Protocol.Framing {
	case "", "cmd16", "length16", "cmd32", "custom":
	default:
		return fmt.Errorf("prism/assembly: validate: unsupported framing %q", c.Protocol.Framing)
	}
	switch c.Log.Level {
	case "", "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("prism/assembly: validate: unsupported log.level %q", c.Log.Level)
	}
	return nil
}
