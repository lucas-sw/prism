// Package ir 是生成器的中间表示：所有关键字语义在这里一次性算完。
//
// 下游的 Emitter 只读本包结构体，**禁止**再回头解析 TOML 或推断业务规则。
package ir

import (
	"time"
)

// Project 是一次生成的完整输入（不可变）。
type Project struct {
	// Module 是 go.mod 里的 module 路径。
	Module string
	// Services 是含端点的服务，按名字排序。
	Services []Service
	// Protos 是按 .proto 绝对路径去重后的协议文件。
	Protos []string
	// Facades 是由 services/*/api.go 的 AST 扫描得到的对外接口。
	Facades []Facade
}

// Service 是一个已归一化的服务（1 个含 listen/dial 的 TOML）。
type Service struct {
	// Name 是服务名，同时是 services/<name>/ 与 Go 包名。
	Name string
	// Role 是 server 或 client（由 listen/dial 推导，不再存原始字符串）。
	Role Role
	// Scheme 是 tcp 或 udp。
	Scheme string
	// Addr 是去掉 scheme 后的 host:port。
	Addr string
	// Reconnect 是客户端重拨间隔（服务端无意义）。
	Reconnect time.Duration
	// Timeout 是 Call 默认超时。
	Timeout time.Duration
	// Proto 是协议文件的绝对路径。
	Proto string
	// Codec 是编解码规格。
	Codec CodecSpec
	// Cache 是服务级缓存规格（每个服务独占一份实例）。
	Cache CacheSpec
	// DB 是服务级数据层规格（未启用时不生成任何 db 接线）。
	DB DBRef
	// Routes 是合并后的完整路由表（含经驱动的规范化结果）。
	Routes []Route
}

// CacheSpec 是一个服务的缓存装配参数。
type CacheSpec struct {
	Enabled    bool
	Shards     int
	TTL        time.Duration
	MaxEntries int
}

// DBRef 是一个服务的数据层装配参数。
type DBRef struct {
	Enabled       bool
	DSN           string
	LogSQL        bool
	SlowThreshold time.Duration
	BusyTimeout   time.Duration
	MaxReadConns  int
}

// Role 是服务角色。
type Role string

const (
	// RoleServer 表示监听端。
	RoleServer Role = "server"
	// RoleClient 表示拨号端。
	RoleClient Role = "client"
)

// Incoming 返回本端接收请求的对端角色。
func (s Service) Incoming() Role {
	if s.Role == RoleClient {
		return RoleServer
	}
	return RoleClient
}

// HasBind 报告是否存在登录绑定路由。
func (s Service) HasBind() bool {
	for _, r := range s.Routes {
		if r.Bind != "" {
			return true
		}
	}
	return false
}

// BindRoute 返回登录绑定路由。
func (s Service) BindRoute() (Route, bool) {
	for _, r := range s.Routes {
		if r.Bind != "" {
			return r, true
		}
	}
	return Route{}, false
}

// IntervalRoute 返回第一条周期发送路由（保留兼容）。
func (s Service) IntervalRoute() (Route, bool) {
	rs := s.IntervalRoutes()
	if len(rs) == 0 {
		return Route{}, false
	}
	return rs[0], true
}

// IntervalRoutes 返回本端发起的全部周期路由。
//
// 一个服务可以声明任意多条 interval：每条都会生成独立的任务，
// 由调度器各自计时（任务名取 route name，必须唯一）。
func (s Service) IntervalRoutes() []Route {
	var out []Route
	for _, r := range s.Routes {
		if r.Interval > 0 && r.From == s.Role {
			out = append(out, r)
		}
	}
	return out
}

// IncomingRoutes 返回本端作为接收方的请求（对端发起）。
func (s Service) IncomingRoutes() []Route {
	var out []Route
	for _, r := range s.Routes {
		if r.From == s.Incoming() {
			out = append(out, r)
		}
	}
	return out
}

// OutgoingRoutes 返回本端发起的请求。
func (s Service) OutgoingRoutes() []Route {
	var out []Route
	for _, r := range s.Routes {
		if r.From == s.Role {
			out = append(out, r)
		}
	}
	return out
}

// CodecSpec 是编解码规格。
type CodecSpec struct {
	// Type 是驱动名：cmd16 / cmd32 / envelope。
	Type string
	// Options 是 [codec] 块里除 type 外的参数，原样透传给驱动。
	Options map[string]any
}

// Route 是一条已归一化的路由。
type Route struct {
	// Name 是生成的 Go 方法名（已从 req 推导）。
	Name string
	// From 是发起方。
	From Role
	// Req / Resp 是消息名；Resp 为空即单向通知。
	Req  string
	Resp string
	// Cmd / RespCmd 是命令号（envelope 由驱动回填）。
	Cmd     uint32
	HasCmd  bool
	RespCmd uint32
	HasResp bool
	// Bind 是登录绑定的身份字段（key）。
	Bind string
	// BindValue 是该字段在客户端发送时填入的值；空表示用本端 ClientID。
	BindValue string
	// BindMethod 覆盖 reqctx 上身份方法的名称；空则由字段名推导。
	BindMethod string
	// Interval 是周期发送间隔；0 表示非周期。
	Interval time.Duration
	// Handler 是该路由归属的 handler 文件名（来自契约 handler 键）。
	Handler string
}

// Model 是一条路由的收发模型。
type Model int

const (
	// ModelSendRecv 发出去并等应答（请求-应答）。
	ModelSendRecv Model = iota
	// ModelSendOnly 只发不收（单向通知）。
	ModelSendOnly
	// ModelRecvSend 收进来再回（服务端处理请求）。
	ModelRecvSend
	// ModelRecvOnly 只收不发（纯接收）。
	ModelRecvOnly
)

// String 返回模型名（供生成器分支与日志使用）。
func (m Model) String() string {
	switch m {
	case ModelSendRecv:
		return "send-recv"
	case ModelSendOnly:
		return "send-only"
	case ModelRecvSend:
		return "recv-send"
	case ModelRecvOnly:
		return "recv-only"
	}
	return "unknown"
}

// Model 返回本路由在**本端**视角下的收发模型。
//
// 四种模型 = 「谁发起」× 「要不要回」，决策一次算完，
// 生成器不再到处写 if r.Unary()。
func (r Route) Model(role Role) Model {
	outgoing := r.From == role
	hasResp := r.Resp != ""
	switch {
	case outgoing && hasResp:
		return ModelSendRecv
	case outgoing:
		return ModelSendOnly
	case hasResp:
		return ModelRecvSend
	}
	return ModelRecvOnly
}

// Unary 判断是否单向通知（无应答）。
func (r Route) Unary() bool { return r.Resp == "" }

// Facade 是一个服务对外暴露的接口（来自 services/<name>/api.go 的 AST）。
type Facade struct {
	// Service 是服务名。
	Service string
	// Type 是 api.go 里的接收者类型名（通常是 API）。
	Type string
	// Methods 是导出方法。
	Methods []Method
}

// Method 是一个导出方法签名。
type Method struct {
	Name    string
	Params  string
	Results string
}

// GoIdent 把 snake_case / kebab-case 转 PascalCase。
func GoIdent(s string) string {
	var b []byte
	up := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '_' || c == '-' || c == '.':
			up = true
		case up && c >= 'a' && c <= 'z':
			b = append(b, c-('a'-'A'))
			up = false
		default:
			b = append(b, c)
			up = false
		}
	}
	return string(b)
}
