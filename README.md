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
prism generate && go mod tidy && go run .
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
| **可插拔线格式** | `cmd16` / `cmd32` 内置，私有协议用 `[codec] type="custom"` 注入 `wire.Codec` |
| **两种传输** | `tcp://` 与 `udp://`，业务代码完全无感（UDP 一报文一帧，不加长度前缀） |
| **五种处理器形态** | `handle` 收+回 / `notify` 只收 / `once` 一次 / `periodic` 周期 / `emit` 按需推送 |
| **依赖挂在 handler 上** | `h.Session` / `h.SetTimer`；缓存走 `cache.Set/Get`，数据库走 `db.DB()`，代理走 `httpproxy.Proxy()` |
| **一报文一文件** | 每条路由一个文件，文件名 = 方法名，全部平铺在 `handler/` |
| **`z_` 前缀 = 不要改** | `z_handler` / `z_tasks` / `z_session` 每次覆盖；`z_timer` 首次生成后归你 |
| **public 暴露能力** | 入站路由暴露处理能力、`emit` 路由暴露发送能力，其他模块经 `app.<Svc>` 调用 |
| **可持有句柄** | `boot.New` 只装配；`svc.Run` 才监听（阻塞）；`svc.Stop` 幂等；`svc.API/svc.Handler` 可直接调 |
| **SQL → model** | 契约同目录的 `*.sql` 自动生成 gorm 风格的 model（基于 `pkg/db`，不引入 gorm） |
| **文件代理** | `[httpproxy]` 随服务启动：OSS 回源（AK/SK 签名）+ U 盘直读 + 本地缓存 |
| **零循环依赖** | `services/A` 禁止 import `services/B`，跨服务只经 `app` |

## 分层架构

```text
L7 业务    services/<svc>/handler/*.go        手写
L6 装配    pkg/assembly                       Config + Blueprint → Runtime
L5 生成    internal/generate                       IR → Driver → Emitter → Sink
L4 交互    pkg/interaction                    消息编解码 / 中间件 / Hook / Egress
L3 会话    pkg/session                        配对 / 派发 / 身份 / 有序关闭
L2 线协议  pkg/wire                           Frame / Codec / CodecFactory
L1 传输    pkg/net                            TCP / UDP / FrameIO
```

| 层 | 职责 | 红线 |
|---|---|---|
| L1 `pkg/net` | 连接与原始字节收发；`FrameIO` 给 L2 提供「一帧的读写作用域」：TCP 是缓冲流，UDP 一次读整包 | **不解析任何协议字节** |
| L2 `pkg/wire` | 分帧、魔数、长度、CRC、加解密、命令号；每连接一个 `Codec` | **不 import protobuf**，不解释载荷 |
| L3 `pkg/session` | 方向判定、关联号、请求应答配对、并发派发、身份绑定、优雅关闭 | 不拼帧、不解析载荷 |
| L4 `pkg/interaction` | `Payload ↔ 业务消息`、中间件链、Hook、`Egress` | 不碰连接字节 |
| L6 `pkg/assembly` | 配置 + 生成物 → `Runtime`（`Build` 不联网） | 不反向依赖业务包 |

`archtest` 用 `go list -deps` 断言这条单向依赖，并额外锁死两条：
L2/L3 不得 import protobuf；`pkg/cache`、`pkg/db` 不得反向依赖框架层。

**私有协议只需实现一个接口。** 内置的 `cmd16` / `cmd32` 就是 `wire.LenCmdCodec`
的两个预设；DCPS（TCP + 魔数 + CRC32）与 CISS（UDP + AES-ECB + 动态密钥）
这类协议在契约里写：

```toml
[codec]
type = "custom"
file = "dcps.go"      # 实现 WireCodec() wire.CodecFactory
```

业务文件实现 `wire.Codec` 的 `ReadFrame` / `WriteFrame` 两个方法即可；
生成的 `New` 会把它装进 `Blueprint.Wire`，每条连接创建一个实例，
因此「协商出来的密钥」这类状态天然属于该连接。
密钥由 L4 在业务层写回：`h.Session.WireCodec(ctx)` 拿到底层 `wire.Codec`。

## 契约

```toml
name      = "device_server"        # 服务名（= services/<name>/ 与 Go 包名）
listen    = "tcp://127.0.0.1:19700"  # 或 dial，二者只能有一个
proto     = "device.proto"
codec     = "cmd16"
reconnect = "2s"
timeout   = "5s"

[cache]                            # 可选：服务级缓存
enabled = true
shards  = 8
ttl     = "10m"

[httpproxy]                        # 可选：随服务启动的边缘文件代理
enabled     = true
addr        = "0.0.0.0:8080"       # 别的板子也能来拉包
cache_dir   = "/tools/repos"
max_size_mb = 4096
oss         = "https://bucket.oss-cn-hangzhou.aliyuncs.com"
oss_ak      = "LTAI..."            # 配 AK/SK 走 OSS 驱动；不配则按 URL 模板回源
oss_sk      = "..."

[[route]]
from     = "client"
req      = "LoginReq"
resp     = "LoginAns"
req_cmd  = 0x01
resp_cmd = 0x81
kind     = "once"                  # 连接建立后调用一次
bind     = "device_mac"            # 客户端登录帧里表示身份的字段

[[route]]
from     = "client"
req      = "HeartbeatReq"
resp     = "HeartbeatAns"
req_cmd  = 0x02
resp_cmd = 0x82
kind     = "periodic"
interval = "30s"                   # 周期默认值，填进 Timer()

[[route]]
from   = "client"
req    = "OtaTaskNotifyReq"
resp   = "OtaTaskNotifyAns"
req_cmd  = 0x22
resp_cmd = 0xA2
kind   = "emit"                    # 只生成发送方法，业务按需推送
```

每个键的类型、默认值、校验规则和对应产物，见 [TOML 关键字参考](docs/TOML.md)。

## 关键字速查

顶层：

| 键 | 默认 | 说明 |
|---|---|---|
`name` | 文件名推导 | 服务名 = 目录名 = 包名 |
`listen` / `dial` | — | 端点与角色，二选一 |
`proto` | 同目录 `.proto` | 协议文件 |
`codec` | `cmd16` | `cmd16` / `cmd32`；私有帧格式用 `[codec] type="custom"` + `file` |
`use` | — | 复用 `*.spec.toml`（仅 1 层） |
`reconnect` / `timeout` | `2s` / `5s` | 重拨间隔 / 请求超时 |
`lease` | `0`（关闭） | 空闲租约：超过该时长没有入站帧就判定离线 |
`order` | 未指定 | 启动次序，越小越先；默认 server 先、client 后 |
`cache` | 关闭 | 服务级缓存 |
`httpproxy` | 关闭 | 文件代理（OSS 回源 / U 盘 / 缓存） |
`[[task]]` | — | 不绑报文的本地周期任务：`name` + `interval` |

`[[route]]`：

| 键 | 默认 | 说明 |
|---|---|---|
`from` | 必填 | `client` / `server`，谁发起 |
`req` / `resp` | — | 消息名；省略 `resp` 即单向通知 |
`req_cmd` / `resp_cmd` | — | 命令号 |
`kind` | 按方向推导 | `handle` / `notify` / `once` / `periodic` / `emit` |
`interval` | — | `periodic` 的默认周期 |
`interval_from` | — | 应答里可改周期的字段名（仅客户端） |
`bind` | — | 客户端登录帧的身份字段（整数会转成十进制字符串） |
`bind_method` | `To`+字段 | 覆盖身份方法名 |
`public` | `false` | 暴露到 `api.go` / `app`（入站路由或 `emit`） |

方法名固定为报文名去掉 `Req` 后缀（`CheckOTAReq` → `CheckOTA`），不能自定义。

## 工程结构

```text
proto/<group>/                 *.proto + *.{server,client}.toml + *.sql（手写）
                               + <codec>.go（私有线格式，[codec] file 指向）

app/                           用户可见的部分
├── common/log.go              进程级日志 common.Log（生成）
└── service/                   跨服务门面 app.<Service>（生成）

internal/                      生成物，一般不用看
├── boot/z_boot.go             启动编排
├── boot/<svc>/z_run.go        New / Run / Stop 句柄
├── boot/<svc>/z_codec.go      命令表 + 应答配对
├── boot/<svc>/z_bind.go       登录身份提取（声明 bind 时）
├── boot/<svc>/z_frame.go      自定义线格式适配器（codec = "custom" 时）
└── pb/<group>/                消息代码 + z_prism.go 命令号常量

services/<service>/            手写为主
├── api.go                     对外门面（有 public 路由时生成）
├── cache/                     声明 [cache] 才有
│   ├── cache.go               单例 + 泛型 Set/Get/GetOrSet（覆盖）
│   ├── key.go                 缓存键（首次生成，归你）
│   └── cmodel.go              缓存类型与 TTL（首次生成，归你）
├── httpproxy/                 声明 [httpproxy] 才有
│   └── httpproxy.go           代理单例（覆盖）
├── db/                        *.sql → struct + CRUD，含 db.go 连接单例
│   └── migrations/            SQLite 建表 DDL（生成）
└── handler/
    ├── handler.go             Handler 结构体（手写，可加字段）
    ├── z_session.go           出站会话 Send / SendNoReply（每次覆盖）
    ├── z_handler.go           入站分发表（每次覆盖）
    ├── z_tasks.go             Once() / Tasks()（每次覆盖）
    ├── z_timer.go             每条周期任务的默认间隔（首次生成后归你）
    ├── login.go               业务方法：全部平铺在 Handler 上
    └── <task>.go              本地周期任务（[[task]]）
main.go                        入口，只调用 boot.MustRun(ctx)
```

## 五种处理器形态

| 形态 | 契约 | 业务方法 | 驱动 |
|---|---|---|---|
| `handle` | 对端发起 + `resp` | `(ctx, req) (*pb.Ans, error)` | 收到报文，返回值回包 |
| `notify` | 对端发起 + 无 `resp` | `(ctx, req) error` | 收到报文，不回包 |
| `once` | 本端发起 + `kind = "once"` | `(ctx) error` | 连接建立后一次（登录） |
| `periodic` | 本端发起 + `kind = "periodic"` | `(ctx) error` + `Timer(task)` | 按周期（心跳、上报） |
| `emit` | 本端发起 + `kind = "emit"` | `(ctx, req) (*pb.Ans, error)` | **业务按需调**，框架不调度 |

```go
// handle：收 + 回
func (h *Handler) Login(ctx context.Context, req *pb.LoginReq) (*pb.LoginAns, error) {
    return &pb.LoginAns{Ok: true}, nil
}

// periodic：自己构造报文、自己发
func (h *Handler) Heartbeat(ctx context.Context) error {
    var ans pb.HeartbeatAns
    return h.Session.Send(ctx, pb.CmdHeartbeat, &pb.HeartbeatReq{}, &ans)
}

// emit：框架生成发送入口，业务在合适的时机调用
func (h *Handler) OtaTaskNotify(ctx context.Context, req *pb.OtaTaskNotifyReq) (*pb.OtaTaskNotifyAns, error) {
    ans := &pb.OtaTaskNotifyAns{}
    if err := h.Session.Send(ctx, pb.CmdOtaTaskNotify, req, ans); err != nil {
        return nil, err
    }
    return ans, nil
}

// 默认周期；运行期可用 h.SetTimer(TaskHeartbeat, d) 改
func (h *Handler) Timer(task string) time.Duration {
    switch task {
    case TaskHeartbeat:
        return 30 * time.Second
    }
    return 0
}
```

## public：把能力暴露给其他模块

`public` 有两处落点：**入站路由**暴露处理能力，**`emit` 路由**暴露发送能力。

```toml
[[route]]                    # 暴露处理能力
from     = "server"
req      = "ChargingStatePullReq"
resp     = "ChargingStatePullAns"
req_cmd  = 0x31
resp_cmd = 0xB1
public   = true

[[route]]                    # 暴露发送能力
from     = "client"
req      = "ReportReq"
resp     = "ReportAns"
req_cmd  = 0x02
resp_cmd = 0x82
kind     = "emit"
public   = true
```

生成 `services/<svc>/api.go`（每次覆盖）与 `app/facade.go`：

```go
// services/<svc>/api.go
func (a *API) ChargingStatePull(ctx context.Context, req *pb.ChargingStatePullReq) (*pb.ChargingStatePullRes, error) {
    return a.h.ChargingStatePull(ctx, req)
}

// app/facade.go
var Dcps DcpsAPI
type DcpsAPI interface {
    ChargingStatePull(ctx context.Context, req *pb.ChargingStatePullReq) (*pb.ChargingStatePullRes, error)
}
```

其他模块直接调用：

```go
ans, err := app.Dcps.ChargingStatePull(ctx, &pb.ChargingStatePullReq{})
```

跨服务调用没有入站连接：`ClientID` 为空、`Conn` 为 nil，不要在其中做定向推送。

## 业务里能拿到什么

业务方法第一个参数是标准 `context.Context`；依赖在 `Handler` 与包级单例上：

```go
func (h *Handler) Report(ctx context.Context, req *pb.ReportReq) (*pb.ReportAns, error) {
    // 缓存
    v, _ := cache.Get[string]("lot:" + req.GetClientId())
    // 数据库（契约有 *.sql 或 [cache] 时可用）
    _, _ = db.DB().ExecContext(ctx,
        "INSERT INTO samples (client_id) VALUES (?)", req.GetClientId())
    // 请求-应答 / 单向
    var ack pb.PushAns
    _ = h.Session.Send(ctx, pb.CmdPush, &pb.PushReq{Text: v}, &ack)
    _ = h.Session.SendNoReply(ctx, pb.CmdNotify, &pb.Notify{Text: "hi"})
    // 服务端定向：参数类型跟随契约 bind 字段（这里 bind = "terminal_id"，int32）
    _ = h.Session.SendNoReply(ctx, []int32{1, 2, 3}, pb.CmdNotify, &pb.Notify{Text: "hi"})
    // 单台就是单元素切片；群发直接用设备清单（类型同样来自 bind）
    _ = h.Session.Send(ctx, []int32{req.GetTerminalId()}, pb.CmdPush, &pb.PushReq{}, &ack)
    _ = h.Session.SendNoReply(ctx, h.Session.OnlineClientIds(), pb.CmdNotify, &pb.Notify{Text: "hi"})
    // 运行期改周期（任务名 = 方法名）
    _ = h.SetTimer(TaskHeartbeat, 10*time.Second)
    return &pb.ReportAns{Ok: true}, nil
}
```

每个工具一个包：声明了 `[cache]` 才有 `cache.Set/Get`，声明了 `[db]` 才有 `db.DB()`，声明了 `[httpproxy]` 才有 `httpproxy.Proxy()`。没声明就不生成，用错在编译期报错。

## `*.sql` → model

把 `CREATE TABLE` 放在**契约同目录**，`prism generate` 生成 `services/<svc>/db/`：

```sql
CREATE TABLE `ota` (
    taskid         TEXT NOT NULL PRIMARY KEY,  -- 升级任务编号
    stage          INTEGER NOT NULL DEFAULT 1, -- 阶段
    is_done        INTEGER NOT NULL DEFAULT 2, -- 1 完成 2 未完成
    createtime     INTEGER NOT NULL,
    updatetime     INTEGER NOT NULL
);
```

生成（风格对齐 gorm，但底层是 `pkg/db`）：

```go
type Ota struct {
    Taskid     string `col:"taskid" primary_key:"true"`
    Stage      int32  `col:"stage"`
    IsDone     int32  `col:"is_done"`
    Createtime int32  `col:"createtime"`
    Updatetime int32  `col:"updatetime"`
}

row := &db.Ota{Taskid: "t1", Stage: 1, IsDone: 2}
_ = row.Create()

got, _ := (&db.Ota{Taskid: "t1"}).Get()        // 不存在返回 (nil, nil)
_ = got.Modify(map[string]any{"stage": 4})
list, total, _ := db.QueryOta().
    Where(db.OtaCol.IsDone.Eq(2)).
    Find()
_ = got.Remove()
```

方法不传 `db`：内部用 `DB()`（同包）。建表 DDL 由 `db/migrations` 包内嵌，
启动时 `db.Migrate` 执行（MySQL 结构自动转写为 SQLite）。

## `[httpproxy]`：边缘文件代理

随服务启动一个 HTTP 文件代理，供本机 OTA 与其他设备拉包：

```text
GET /f/<key>        下载；支持 Range / HEAD / ETag
GET /proxy?url=     网页/文件下载代理（需在独立 cmd/httpproxy 或 Config 里开启）
GET /files          只读文件列表（需开启 WebUI）
GET /api/files      文件列表 JSON
POST /api/upload    上传到指定目录（需配置 UploadDir + UploadToken）
```

| 键 | 默认 | 说明 |
|---|---|---|
| `enabled` | `false` | 是否随服务启动 |
| `addr` | `:8080` | 监听地址 |
| `self_addr` | 空 | 对外访问基础地址；空则由 `addr` 推导 |
| `cache_dir` | `/tools/repos` | 缓存目录 |
| `max_size_mb` | `4096` | 缓存上限 |
| `oss` | 空 | OSS 基础地址；配 AK/SK 走 OSS 驱动，否则走 URL 模板 |
| `oss_ak` / `oss_sk` | 空 | OSS 签名；必须成对 |
| `usb_dir` | 空 | 本地目录 / U 盘挂载点，走 `file` 驱动 |

```toml
[httpproxy]
enabled     = true
addr        = "0.0.0.0:8080"
self_addr   = "http://192.168.1.10:8080"
cache_dir   = "/tools/repos"
max_size_mb = 4096
oss         = "https://bucket.oss-cn-hangzhou.aliyuncs.com"
oss_ak      = "LTAI..."
oss_sk      = "..."
```

业务里拼下载地址：

```go
fp := httpproxy.Proxy()
if fp == nil {
    return nil, errors.New("契约未启用 [httpproxy]")
}
return &pb.CheckOTAAns{Url: httpproxy.URL("fw/app_v2.bin")}, nil
```

`httpproxy.URL` 生成 `http://<self_addr>/f/<key>`；`Proxy()` 用于直接操作代理。

## 边界

框架刻意不做的事（避免变成"什么都管"）：

| 不做 | 说明 |
|---|---|
框架内建面板 | 观测走 `Runtime.Subscribe` + `ToObserve()` 的只读 HTTP，UI 由外部实现 |
缓存/限流策略 | 只给装载能力，策略留在业务 |
gorm | model 层基于 `pkg/db` 的轻量查询构造器，不引入 gorm |
MQTT | broker 语义与 `Listen/Dial` 不兼容，建议走外部网关 |
QoS 去重 | UDP/MQTT 的重复投递需业务幂等 |

已知限制：

- 一个服务一个 `codec`（不能按路由选线格式）
- `use` 只支持 1 层继承
- `cmd16` 无关联号槽位，同一命令单在途（并发用 `cmd32`）
- `bind` 只能指向 string 或整数标量
- `store` / `model` / `z_*` 是生成物，手改会在下次 `gen` 被覆盖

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
- `cmd16` 无关联号槽位，同一命令单在途（并发用 `cmd32`）

## CLI

```bash
prism init [dir] [-m <module>]   # 初始化可运行工程
prism generate                        # 生成 app/，补 services/ 骨架与 model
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
