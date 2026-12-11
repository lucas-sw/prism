// Package ir 是生成器的中间表示：所有关键字语义在这里一次性算完。
//
// 下游的 Emitter 只读本包结构体，**禁止**再回头解析 TOML 或推断业务规则。
package ir

import (
	"time"

	"github.com/lucas-sw/prism/internal/gen/sqlmodel"
)

// Project 是一次生成的完整输入（不可变）。
type Project struct {
	// Root 是工程根（go.mod 所在目录）的绝对路径。
	Root string
	// Module 是 go.mod 里的 module 路径。
	Module string
	// Services 是含端点的服务，按名字排序。
	Services []Service
	// Protos 是按 .proto 绝对路径去重后的协议文件。
	Protos []string
	// SQL 是按服务名索引的表结构（扫描 TOML 同目录的 *.sql）。
	SQL map[string][]sqlmodel.Table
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
	// Order 是显式启动次序（TOML order = N），0 表示未指定：
	// 未指定时由 pkg/app 按「server 先、client 后，同角色按名字」排序。
	Order int
	// Timeout 是 Call 默认超时。
	Timeout time.Duration
	// Lease 是空闲租约：超过该时长没有入站帧就判定离线。0 表示关闭。
	Lease time.Duration
	// Proto 是协议文件的绝对路径。
	Proto string
	// ProtoDir 是协议文件所在目录（用于把自写 codec 的文件路径换成 Go 导入路径）。
	ProtoDir string
	// Codec 是编解码规格。
	Codec CodecSpec
	// Cache 是服务级缓存规格（每个服务独占一份实例）。
	Cache CacheSpec
	// DB 是服务级数据层规格（未启用时不生成任何 db 接线）。
	DB DBRef
	// Routes 是合并后的完整路由表（含经驱动的规范化结果）。
	Routes []Route
	// Tasks 是不绑报文的本地周期任务（[[task]]）。
	Tasks []LocalTask
	// FileProxy 是随服务启动的文件代理（未启用时不生成任何接线）。
	FileProxy FileProxySpec
}

// LocalTask 是一条本地周期任务：只吃上下文，不上报文。
type LocalTask struct {
	// Name 是生成的方法名与任务名。
	Name string
	// Interval 是默认周期。
	Interval time.Duration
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

// Pkg 返回本服务的 Go 内部包前缀，例如 example.com/app/services/srv。
func (s Service) Pkg(module string) string {
	return module + "/services/" + s.Name
}

// Dir 返回本服务的源码目录（相对工程根）。
func (s Service) Dir() string { return "services/" + s.Name }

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

// PublicRoutes 返回声明了 public 的入站路由（可被其他服务调用）。
func (s Service) PublicRoutes() []Route {
	var out []Route
	for _, r := range s.Routes {
		if !r.Public {
			continue
		}
		// 入站路由暴露处理能力；emit 路由暴露发送能力。
		if r.From == s.Incoming() || r.Kind == KindEmit {
			out = append(out, r)
		}
	}
	return out
}

// TriggerRoutes 返回本端发起的全部定时路由。
//
// 每条都会生成独立任务，由调度器各自计时；
// login_after 与 interval 可叠加，见 Trigger。
func (s Service) TriggerRoutes() []Route {
	var out []Route
	for _, r := range s.Routes {
		if r.From == s.Role && r.IsTask() {
			out = append(out, r)
		}
	}
	return out
}

// OnceRoutes 返回本端发起、连接建立后只调一次的路由。
// OnceRoutes 返回本端发起的、连接建立后执行一次的路由。
//
// 登录（bind）永远排在最前：连接建立后的第一件事就是登录，
// 其它一次性任务（校时、拉配置）必须等身份登记完成之后再发。
// 这里用排序保证，而不是指望用户把登录写在契约的第一行。
func (s Service) OnceRoutes() []Route {
	var login, rest []Route
	for _, r := range s.Routes {
		if r.From != s.Role || r.Kind != KindOnce {
			continue
		}
		if r.Bind != "" {
			login = append(login, r)
			continue
		}
		rest = append(rest, r)
	}
	return append(login, rest...)
}

// PeriodicRoutes 返回本端发起的周期路由。
func (s Service) PeriodicRoutes() []Route {
	var out []Route
	for _, r := range s.Routes {
		if r.From == s.Role && r.Kind == KindPeriodic {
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

// FileProxySpec 是文件代理的装配参数。
type FileProxySpec struct {
	Enabled          bool
	Addr             string
	SelfAddr         string
	OSS              string
	USBDir           string
	CacheDir         string
	MaxSizeMB        int64
	MaxConcurrent    int
	DownloadTimeout  time.Duration
	OSSAK            string
	OSSSK            string
	OSSSign          string
	OSSRegion        string
	OSSTLSCA         string
	OSSTLSClientCert string
	OSSTLSClientKey  string
}

// CodecSpec 是编解码规格。
type CodecSpec struct {
	// Type 是驱动名：cmd16 / cmd32 / envelope。
	Type string
	// Options 是 [codec] 块里除 type 外的参数，原样透传给驱动。
	Options map[string]any
	// Custom 指业务自写的 codec 实现文件（相对契约文件）；非空时
	// gen/boot 不再生成 envelope.go，而是调用业务提供的 EnvelopeCodec()。
	Custom string
}

// Kind 是处理器形态：框架据此生成不同的方法签名与驱动方式。
type Kind string

const (
	// KindNone 表示该路由不生成客户端发起方法（旧行为，保持兼容）。
	KindNone Kind = ""
	// KindHandle 是入站「收 + 回」：handler 返回应答报文。
	KindHandle Kind = "handle"
	// KindNotify 是入站「只收」：handler 返回 error，不回包。
	KindNotify Kind = "notify"
	// KindOnce 是出站「一次性发收」：连接建立后调用一次。
	KindOnce Kind = "once"
	// KindPeriodic 是出站「周期性发收」：按 Timer 周期调用。
	KindPeriodic Kind = "periodic"
	// KindEmit 是出站「按需推送」：只生成方法，不注册任何调度，
	// 由业务在合适时机自行调用（如 OTA 进度上报）。
	KindEmit Kind = "emit"
)

// Trigger 是一条路由的发送时机（登录后延迟 + 周期）。
//
// 两个属性可叠加：login_after 决定「登录后多久发第一包」，
// interval 决定「之后每多久发一次」。
type Trigger struct {
	// LoginAfter 是登录成功后延迟多久首次发送；0 表示不等登录。
	LoginAfter time.Duration
	// Interval 是周期间隔；0 表示只发一次。
	Interval time.Duration
}

// Enabled 报告是否声明了任何触发条件。
func (t Trigger) Enabled() bool { return t.LoginAfter > 0 || t.Interval > 0 }

// Route 是一条已归一化的路由。
type Route struct {
	// Name 是生成的 Go 方法名，固定为 req 去掉 Req 后缀（与报文 1:1）。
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
	// BindMethod 是登录身份的业务自定义校验规则名（见 BindRules）。
	//
	// 历史上它用于覆盖 reqctx 上的身份方法名，该机制已删除；
	// 现在改写为「防呆规则集」：在框架内置校验（非空 / 可打印 / 长度）
	// 之外追加业务规则，生成的 z_bind.go 会把它装上。
	BindMethod string
	// Public 为真时该路由生成对外 API，其他服务可经 app.<Svc> 调用。
	Public bool
	// Trigger 是发送时机，仅发起端有意义（旧写法，恒等于 Kind 的推导来源）。
	Trigger Trigger
	// Kind 是处理器形态。
	Kind Kind
	// Interval 是 periodic 的默认周期。
	Interval time.Duration
	// IntervalFrom 指应答消息里可覆盖周期的字段名；空表示不可覆盖。
	IntervalFrom string
	// IntervalTask 是 IntervalFrom 要改的那个任务名。
	//
	// 空表示「改自己的周期」（periodic 路由的默认行为）。
	// 登录帧（once）必须显式指定或用唯一周期任务推导：登录应答里
	// 下发心跳周期是常见协议，而登录自己并不周期执行。
	IntervalTask string
}

// Incoming 报告该路由是否由对端发起（本端接收）。
func (r Route) Incoming(role Role) bool { return r.From != role }

// Outgoing 报告该路由是否由本端发起。
func (r Route) Outgoing(role Role) bool { return r.From == role }

// EffectiveKind 返回实际生效的处理器形态。
//
// 契约里没写 kind 的入站路由按 resp 推导（有回包 = handle，无回包 = notify），
// 这让手写 IR 与旧契约都能产出同样的方法。
func (r Route) EffectiveKind(role Role) Kind {
	if r.Kind != KindNone {
		return r.Kind
	}
	if r.Incoming(role) {
		if r.Resp != "" {
			return KindHandle
		}
		return KindNotify
	}
	return KindNone
}

// EmitRoutes 返回本端发起的、由业务手动推送的路由。
func (s Service) EmitRoutes() []Route {
	var out []Route
	for _, r := range s.Routes {
		if r.From == s.Role && r.Kind == KindEmit {
			out = append(out, r)
		}
	}
	return out
}

// IsTask 报告该路由是否由调度器驱动（once / periodic）。
func (r Route) IsTask() bool { return r.Kind == KindOnce || r.Kind == KindPeriodic }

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
	// NewAPIArgs 是 hand-written NewAPI 的参数个数；-1 表示签名未知（不注入）。
	NewAPIArgs int
}

// Method 是一个导出方法签名。
type Method struct {
	Name    string
	Params  string
	Results string
}

// Snake 把 CamelCase / kebab-case 转成 snake_case（用于文件名与目录名）。
func Snake(s string) string {
	var b []byte
	rs := []rune(s)
	for i, r := range rs {
		if r == '-' || r == ' ' {
			r = '_'
		}
		if r >= 'A' && r <= 'Z' {
			if i > 0 && (!(rs[i-1] >= 'A' && rs[i-1] <= 'Z') || (i+1 < len(rs) && !(rs[i+1] >= 'A' && rs[i+1] <= 'Z'))) {
				b = append(b, '_')
			}
			r += 'a' - 'A'
		}
		b = append(b, byte(r))
	}
	return string(b)
}

// FileName 是方法对应的文件名（不含扩展名）：小写蛇形。
func (r Route) FileName() string { return Snake(r.Name) }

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
