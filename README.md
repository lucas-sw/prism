<div align="center">

<img src="docs/logo.png" width="88" height="88" alt="Prism">

# Prism

**声明式 Protobuf 双端协议框架：一份 `.proto` + 一份 TOML 契约，生成双端胶水与可运行工程。**

[![Go](https://img.shields.io/badge/go-1.21%2B-00ADD8)](https://go.dev)
[![License](https://img.shields.io/github/license/lucas-sw/prism)](LICENSE)

[使用手册](docs/USAGE.md) · [TOML 关键字](docs/TOML.md) · [能力梳理](docs/CAPABILITIES.md) · [在线文档](https://lucas-sw.github.io/prism/)

</div>

---

## 快速开始

```bash
git clone git@github.com:lucas-sw/prism.git && cd prism
make cli && export PATH="$PWD/.bin:$PATH"

prism init demo && cd demo
go mod edit -replace github.com/lucas-sw/prism=$PRISM_REPO   # 未发版时指向本地
prism gen && go mod tidy && go run .
```

**应该看到**双端在同一进程内跑通：

```json
{"msg":"listen","addr":"127.0.0.1:19700","role":"server"}
{"msg":"dial","addr":"127.0.0.1:19700","role":"client","client_id":"echo_client-001"}
{"msg":"reply","msg":{}}
```

## 核心概念

| 概念 | 说明 |
|---|---|
| **1 个 TOML = 1 个服务** | 含 `listen` 或 `dial` 即一个服务；不含端点的 `.spec.toml` 供 `use` 复用（仅 1 层） |
| **三种线格式** | `cmd16` / `cmd32` / `envelope(Packet+oneof)`，改一行 `codec` 即可切换 |
| **两种传输** | `tcp://` 与 `udp://`，业务代码完全无感（UDP 一报文一帧，不加长度前缀） |
| **报文按分组装配** | 一个 `.proto` 一个包：`gen/pb/<group>/`，同名消息跨组不冲突 |
| **四种业务模型** | 收发 / 只发不收 / 收进来再回 / 只收不发，由「谁发起 × 要不要回」决定 |
| **发送时机可叠加** | `trigger.login_after` 管首包、`trigger.interval` 管节奏，可同时写 |
| **一报文一文件** | 每条路由一个文件，文件名 = 方法名；`group` 建目录归组 |
| **public 暴露业务** | 标了 `public` 的路由自动生成 `api.go`，其他服务经 `p.<Svc>` 调用 |
| **服务级资源** | `[cache]` / `[db]` 按服务装配，每服务一份实例，经 `reqctx` 注入 handler |
| **身份在运行时** | 契约只说「哪个字段是身份」，值取运行时 `ClientID`，可用 `SetClientID` 换 |
| **零循环依赖** | `services/A` 禁止 import `services/B`，跨服务只经 `gen/p` 的 `p.<Service>` |

## 契约

```toml
name   = "device_server"        # 服务名（= services/<name>/ 与 Go 包名）
listen = "tcp://127.0.0.1:19700"  # 或 dial，二者只能有一个

[cache]                          # 可选：服务级缓存
enabled = true
shards  = 8
ttl     = "10m"

[db]                             # 可选：服务级数据库（未启用不生成 db 代码）
enabled = true
dsn     = "data/device.db"

[[route]]
group    = "session"             # 业务分组 → handler/session/login.go
from     = "client"
req      = "LoginReq"            # 方法名固定 = Login（与报文 1:1）
resp     = "LoginAns"            # 省略 resp 即单向通知，不回包
req_cmd  = 0x01
resp_cmd = 0x81
bind     = "mac"                 # 身份字段；reqctx 生成 ToMac()
public   = true                  # 可选：生成 API，其他服务经 p.<Svc> 调用

[[route]]
from  = "client"
req   = "HeartbeatReq"
req_cmd = 0x02

[route.trigger]                  # 发送时机：两个属性可叠加
login_after = "5s"               # 登录成功后 5s 首包
interval    = "30s"              # 之后每 30s 一次
```

每个键的类型、默认值、校验规则和对应产物，见 [TOML 关键字参考](docs/TOML.md)。

## 关键字速查

顶层：

| 键 | 默认 | 说明 |
|---|---|---|
`name` | 文件名推导 | 服务名 = 目录名 = 包名 |
`listen` / `dial` | — | 端点与角色，二选一 |
`proto` | 同目录 `.proto` | 协议文件 |
`codec` | `cmd16` | `cmd16` / `cmd32` / `envelope` |
`use` | — | 复用 `*.spec.toml`（仅 1 层） |
`reconnect` / `timeout` | `2s` / `5s` | 重拨间隔 / 请求超时 |
`order` | unset | Start order, smaller first; default server before client |
`cache` / `db` | 关闭 | 服务级缓存与数据库 |

`[[route]]`：

| 键 | 默认 | 说明 |
|---|---|---|
`from` | 必填 | `client` / `server`，谁发起 |
`req` / `resp` | — | 消息名；省略 `resp` 即单向通知 |
`req_cmd` / `resp_cmd` | — | 命令号；`envelope` 可省略（取 oneof 字段号） |
`bind` | — | 身份字段；`reqctx` 生成 `ToXxx()` |
`bind_method` | `To`+字段 | 覆盖身份方法名 |
`group` | — | 业务分组 → `handler/<group>/<msg>.go` |
`public` | `false` | 生成 `api.go`，其他服务经 `p.<Svc>` 调用 |
`trigger` | — | 子表：`login_after`（登录后首包）、`interval`（周期） |

方法名固定为报文名去掉 `Req` 后缀（`CheckOTAReq` → `CheckOTA`），不能自定义。

## 工程结构

```text
proto/<group>/                 *.proto + *.{server,client}.toml + 可选 *.spec.toml（手写）
gen/pb/<group>/                消息代码 + 命令号常量（生成）
gen/p/                         p.Log 与跨服务门面 p.<Service>（生成）
gen/boot/<service>/            编解码装配、启停编排、周期任务（生成）
services/<service>/            手写，只首次生成骨架
├── api.go                     对外契约（有 public 路由时自动生成）
├── reqctx/reqctx.go           请求上下文：Context + Store + To + 身份方法（覆盖）
├── store/store.go             服务独占的 cache / db（首次生成，之后你改）
└── handler/
    ├── handler.go             结构体 + New + Outbound（手写，可加字段）
    ├── z_handler.go           注册表 + 定向查找（每次覆盖）
    ├── wire.go                构造期注入接缝
    ├── on_start.go             生命周期钩子：一个函数一个文件
    ├── on_stop.go
    ├── on_login.go
    ├── on_offline.go
    ├── on_reply.go
    ├── login.go                未分组报文：方法在 Handler 上
    ├── <group>/<msg>.go        分组报文：子包 Service
    └── internal/               自起子服务（sender.go + example/ + .gitkeep）
main.go                        入口，只调用 boot.MustRun(ctx)
```

## 四种业务模型

模型由「谁发起」×「要不要回」决定，与 `trigger` 正交：

| 模型 | 触发 | handler 签名 |
|---|---|---|
`send-recv` | 本端发起、等应答 | 无（由生成任务驱动，结果走 `OnReply`） |
`send-only` | 本端发起、不等应答 | 无（同上） |
`recv-send` | 对端发来、要回 | `(ctx, req) (*pb.Ans, error)` |
`recv-only` | 对端发来、不回 | `(ctx, req) error` |

`trigger` 只能挂在发起端（`send-recv` / `send-only`）：`login_after` 管首包时机、`interval` 管节奏，两者可叠加；不写 `interval` 即只发一次。

```go
// recv-send
func (h *Handler) Login(ctx *reqctx.ReqCtx, req *pb.LoginReq) (*pb.LoginAns, error)
// recv-only
func (h *Handler) OnPush(ctx *reqctx.ReqCtx, req *pb.PushNotify) error
// 本端发出的结果统一在这里收
func (h *Handler) OnReply(cmd uint32, resp proto.Message, err error)
```

## public：把业务暴露给其他服务

```toml
[[route]]
group  = "ota"
public = true
from   = "client"
req    = "CheckOTAReq"
resp   = "CheckOTAAns"
req_cmd  = 0x02
resp_cmd = 0x82
```

生成 `services/<svc>/api.go`（每次覆盖）：

```go
func (a *API) CheckOTA(ctx context.Context, req *pb.CheckOTAReq) (*pb.CheckOTAAns, error) {
    return a.h.CheckOTA(reqctx.NewBackground(ctx, a.h.Store), req)
}
```

其他服务或自起子服务直接调用：

```go
ans, err := p.Srv.CheckOTA(ctx, &pb.CheckOTAReq{Version: "1.0.0"})
```

跨服务调用没有入站连接：`ClientID` 为空、`Conn` 为 nil，不要在其中做定向推送。

## 自起子服务（handler/internal）

```
handler/internal/
├── sender.go            最小出站接口 Sender（Send / Call）
├── example/example.go   骨架：New(sender) / Start(ctx) / Stop()
└── .gitkeep
```

`Outbound` 按角色不同（生成时自动选择）：

| 角色 | `OnLogin` 的 `out` | 用法 |
|---|---|---|
客户端 | `interaction.Sender` | `out.Send(ctx, cmd, req)` —— 就是自己那条连接 |
服务端 | `interaction.Router` | `out.To(clientID).Send(...)` 定向 / `out.Broadcast().Send(...)` 广播 |

客户端接线：

```go
func (h *Handler) OnLogin(ctx context.Context, clientID string, out Outbound) {
    if h.example == nil {
        h.example = example.New(out)   // out 满足 internal.Sender
    }
    h.example.Start(ctx)
}
```

服务端接线（先选定设备，再取 Sender）：

```go
func (h *Handler) OnLogin(ctx context.Context, clientID string, out Outbound) {
    // 定向推给刚登录的设备
    _ = out.To(clientID).Send(ctx, pb.CmdGreetNotify, &pb.GreetNotify{Text: "hello"})
    // 或广播给全部在线设备
    _ = out.Broadcast().Send(ctx, pb.CmdGreetNotify, &pb.GreetNotify{Text: "broadcast"})
}
```

> 服务端调 `rt.Sender()` 没有意义（它指向客户端连接，恒返回离线错误），
> 所以生成器在服务端注入的是 `Router`。

## 业务里能拿到什么

```go
func (h *Handler) Report(ctx *reqctx.ReqCtx, req *pb.ReportReq) (*pb.ReportAns, error) {
    // 本服务的缓存（Cache 为 nil 表示契约未启用 [cache]）
    if v, ok := ctx.Store.Cache.GetString("lot:" + req.GetClientId()); ok {
        _ = v
    }
    // 本服务的数据库（契约未启用 [db] 时 Store.DB 字段根本不存在）
    _, _ = ctx.Store.DB.ExecContext(ctx.Context.Ctx(),
        `INSERT INTO samples (client_id) VALUES (?)`, req.GetClientId())
    // 本次请求的来源身份（契约 bind = "device_mac" → ToDeviceMac）
    id := ctx.ToDeviceMac()
    // 定向发给指定终端（需该终端先 bind 完成身份注册）
    _ = ctx.To(id).Send(pb.CmdPush, body)
    return &pb.ReportAns{Ok: true}, nil
}
```

## `[cache]` / `[db]` 生成什么

只生成**装配**，不生成任何策略：

```go
// services/<svc>/store/store.go（首次生成）
type Store struct {
    Cache *cache.Store   // nil 表示契约未启用 [cache]
    DB    *db.DB         // 字段只在 [db].enabled = true 时出现
}

func New() *Store {
    return &Store{Cache: cache.New(cache.WithShards(8), cache.WithTTL(10*time.Minute))}
}
```

没生成的部分全是业务语义：键命名、什么时候失效、缓存穿透处理、表结构。
`pkg/cache` 提供 `Get/Set/SetTTL/Delete/Prune/Clear/Len`，`pkg/db` 提供
`QueryRowContext/ExecContext/Tx`，直接用即可。

## 边界

框架刻意不做的事（避免变成"什么都管"）：

| 不做 | 说明 |
|---|---|
框架内建面板 | 观测走 `Runtime.Subscribe` + `ToObserve()` 的只读 HTTP，UI 由外部实现 |
缓存/限流策略 | 只给装载能力，策略留在业务 |
MQTT | broker 语义与 `Listen/Dial` 不兼容，建议走外部网关 |
时间轮 | 每任务一个 ticker；任务数 < 20 时更简单也更快 |
QoS 去重 | UDP/MQTT 的重复投递需业务幂等 |

已知限制：

- 一个服务一个 `codec`（不能按路由选线格式）
- `use` 只支持 1 层继承
- `cmd16` 无关联号槽位，同一命令单在途（并发用 `cmd32`/`envelope`）
- `store/store.go` 首次生成，改契约 `[cache]` 参数后需手动同步 `New()`
- 登录 handler 里 `ctx.To(id)` 不可用（绑定发生在 handler 返回之后），立即回包请用 `ctx.Conn`

## CLI

```bash
prism init [dir] [-m <module>]   # 初始化可运行工程
prism gen                        # 生成 gen/，补 services/ 骨架
prism check                      # 契约校验 + 领域隔离红线
prism tree                       # 查看分组 / 服务 / 文件归属
prism doctor [-install]          # 工具链自检与安装
prism doc web [-addr]            # 离线文档 http://127.0.0.1:8099
```

## 开发

```bash
make cli          # 构建 .bin/prism
go test ./...     # 全量测试
go test -race ./...
make arch         # 分层架构断言
```

## 许可

[MIT](LICENSE) © 2026 lucas-sw
