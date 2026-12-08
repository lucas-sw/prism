# Prism 使用手册（V1）

> 一份 `.proto` + 一份 TOML 契约，生成双端协议胶水与可运行工程。你只写业务，框架负责其余。

## 1. 五分钟跑通

```bash
prism init demo && cd demo
prism gen
go run .
```

`prism init` 生成一个可直接运行的双端工程：`echo_client` 每 2 秒发一次 `PingReq`，`echo_server` 回 `PingAns`。

只起其中一个：`go run . -services=echo_server`（或 `PRISM_SERVICES=echo_server go run .`）。
默认顺序是 server 先、client 后；server 监听成功后才会拉起 client。

**应该看到**：

```json
{"msg":"listen","addr":"127.0.0.1:19700","role":"server"}
{"msg":"dial","addr":"127.0.0.1:19700","role":"client","client_id":"echo_client-001"}
{"msg":"reply","msg":{"msg":"ping@00:10:41"}}
```

## 2. 工程目录

```text
demo/
├── proto/<group>/             ★ 你维护：契约（唯一事实来源）
│   ├── <group>.proto          消息定义（不必写 go_package）
│   ├── <group>.server.toml    listen → 服务端
│   ├── <group>.client.toml    dial   → 客户端
│   └── <group>.spec.toml      可选：纯契约，供上面两份 use 复用
├── gen/                       ⚙️ 全自动生成，可随时删除重建
│   ├── pb/<group>/            .pb.go + 命令号常量
│   ├── p/                     跨服务门面：p.Log / p.<Service>
│   └── boot/<service>/        codec.go / bind.go / envelope.go / run.go
├── services/<service>/        ★ 你维护：业务实现
│   ├── api.go                 public 路由生成；否则手写对外门面
│   ├── reqctx/reqctx.go       请求上下文（生成，覆盖）
│   ├── store/store.go         cache / db（首次生成）
│   └── handler/
│       ├── handler.go         结构体 + New + Outbound（首次生成）
│       ├── z_handler.go       注册表（生成，覆盖）
│       ├── on_*.go            生命周期钩子（首次生成）
│       ├── <group>/<msg>.go   业务方法（一报文一文件）
│       └── internal/          自起子服务
├── main.go                    入口：调用 boot.MustRun(ctx)
└── go.mod
```

**所有权**：`gen/` 下全部会被重写；`services/` 与 `proto/` 只在缺失时创建，**永不覆盖**（`reqctx`、`z_handler` 例外，它们随契约覆盖）。

## 3. 契约关键字

**铁律：1 个含 `listen` 或 `dial` 的 TOML = 1 个服务。**

### 端点（6 键）

| 键 | 说明 |
|---|---|
| `name` | 服务名，省略时由文件名推导（`device.server.toml` → `device_server`） |
| `use` | 复用纯契约文件，**只支持 1 层** |
| `listen` | `tcp://host:port` 或 `udp://host:port`，与 `dial` 二选一 |
| `dial` | 同上，客户端必填 |
| `reconnect` | 断线重拨间隔，默认 `2s` |
| `timeout` | Call 默认超时，默认 `5s` |

### 编解码（3 键）

| 键 | 说明 |
|---|---|
| `proto` | 协议文件，默认同名 `.proto` |
| `codec` | `cmd16` \| `cmd32` \| `envelope`，默认 `cmd16` |

有参写法：

```toml
[codec]
type = "envelope"
msg  = "Packet"   # oneof 信封只填 msg
```

### 路由（8 键）

```toml
[[route]]
from     = "client"        # client | server（发起方）
req      = "LoginReq"      # 必填；方法名固定为 Login（与报文 1:1）
resp     = "LoginAns"      # 省略即单向通知
req_cmd  = 0x01
resp_cmd = 0x81
bind     = "device_id"     # 收到后自动绑定连接身份
group    = "session"       # 业务分组 → handler/session/login.go
public   = true            # 生成 api.go，其他服务经 p.<Svc> 调用

[route.trigger]            # 发送时机（仅发起端），两键可叠加
login_after = "5s"         # 登录成功后 5s 首包
interval    = "10s"        # 之后每 10s 一次
```

### 三种线格式

| codec | 线上格式 | 命令号来源 |
|---|---|---|
| `cmd16` | `[2B len][1B cmd][proto]` | 帧首字节 |
| `cmd32` | `[4B len][2B cmd][4B seq][proto]` | 帧首 2 字节；seq 在头部，支持并发 |
| `envelope` | `[2B len][Packet{oneof}]` | oneof 分支字段号（可省略 `req_cmd`） |

切换线格式只改 `codec` 一行，命令号与配对表由 `prism gen` 重新生成。

## 4. 写业务

`prism gen` 只会创建缺失的文件，之后永不覆盖。

默认骨架是**空实现**：契约写完、`gen` 完就能跑通收发，先让链路通，再填业务。

方法名固定为报文名去掉 `Req`（`PingReq` → `Ping`），一报文一个文件：

```go
// services/echo_server/handler/ping.go —— 生成的骨架
func (h *Handler) Ping(ctx *reqctx.ReqCtx, req *pb.PingReq) (*pb.PingAns, error) {
    _ = ctx
    _ = req
    out := &pb.PingAns{}
    return out, nil
}
```

填业务时只改方法体：

```go
func (h *Handler) Ping(ctx *reqctx.ReqCtx, req *pb.PingReq) (*pb.PingAns, error) {
    out := &pb.PingAns{Seq: req.GetSeq(), Msg: "echo: " + req.GetMsg()}
    return out, nil
}
```

各文件职责：

| 文件 | 职责 | 谁维护 |
|---|---|---|
`handler/handler.go` | Handler 结构体、`New()`、`Outbound` 接口 | 你（可加字段） |
`handler/z_handler.go` | 命令号注册表、`SetTo` / `SetLookup` | 生成（覆盖） |
`handler/on_login.go` 等 | 生命周期：启动、登录、断线、应答 | 你 |
`handler/<group>/<msg>.go` | 业务方法，`group` 决定目录 | 你 |
`handler/internal/` | 自起子服务（sender.go + example/） | 你 |
`reqctx/reqctx.go` | 请求上下文 + 身份方法 `ToXxx()` | 生成（覆盖） |
`api.go` | 对外门面；有 `public` 路由时由生成器产出 | 生成或你 |

## 5. 跨服务调用

`services/A` **禁止**直接 import `services/B`（`prism check` 会拦截）。一律经 `gen/p`：

```go
p.Log.Info("...")
p.Cache.Set("k", "v")
p.EchoServer.Version()
```

`gen/p` 只声明纯接口，永不 import `services/*`，因此不存在循环依赖。

## 6. 出站：构造期注入（Setup）

业务要主动往外发东西时，**不需要**先造 handler、再等运行时出来打补丁。

`gen/boot` 生成的是这一段：

```go
bp.Setup = func(rt *assembly.Runtime) (map[uint32]interaction.Handler, error) {
    impl = handler.NewWith(rt)   // 此刻 Egress / ClientConn / Sender 都可用
    return impl.Handlers(), nil
}
rt, err := assembly.Build(cfg, bp)
```

`services/<svc>/handler/wire.go` 是留给你的接缝（只首次生成，之后随便改）：

```go
func NewWith(rt *assembly.Runtime) *Handler {
    h := New()
    h.notifier = senderNotifier{rt.Sender()} // 出站能力在构造期注入
    return h
}
```

三个要点：

| 能力 | 用途 |
|---|---|
| `bp.Setup(rt)` | 运行时核心就绪、尚未收包时回调；与 `bp.Handlers` 互斥 |
| `rt.Sender()` | 绑定本端连接的 `Send`/`Call`，业务不用持有 `Conn`/`Runtime` |
| `rt.OnClose(fn)` | Setup 里拉起的后台任务随 `Shutdown` 逆序关闭；Setup 失败也会执行 |

`Handler` 结构体在 `handler.go`（只首次生成），可以自由加字段；
`z_handler.go` 才是每次覆盖的注册表。

## 7. 日常命令

```bash
prism gen      # 契约 → gen/，并补 services/ 缺失骨架
prism check    # 契约校验 + 领域隔离红线
prism doctor   # 工具链自检
prism doc web  # 打开 http://127.0.0.1:8099
```

## 8. 常见问题

| 现象 | 原因 |
|---|---|
| `未知顶层键` | 契约里有拼错或不支持的键；可用键见 `prism --help` |
| `只支持 1 层继承` | 被 `use` 的文件里又写了 `use` |
| `不得直接 import 服务` | 跨服务请改走 `p.<Service>` |
| `未知编解码器` | `codec` 只能是 cmd16 / cmd32 / envelope |
