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
│   ├── handler/session.go     出站会话 Send / SendNoReply（生成，覆盖）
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

**所有权**：`gen/` 下全部会被重写；`services/` 与 `proto/` 只在缺失时创建，**永不覆盖**（`z_handler.go`、`z_tasks.go`、`session.go` 例外，它们随契约覆盖）。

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

### 路由：`kind` 决定生成什么方法

```toml
[[route]]
from          = "client"       # client | server（发起方）
req           = "LoginReq"     # 必填；方法名固定为 Login（与报文 1:1）
resp          = "LoginAns"
kind          = "handle"       # 接收端：收 + 回
bind          = "device_id"    # 收到后自动绑定连接身份
group         = "session"      # 业务分组 → handler/session/login.go
public        = true           # 生成 api.go，其他服务经 p.<Svc> 调用

[[route]]
from          = "client"
req           = "PingReq"
resp          = "PingAns"
kind          = "periodic"     # 发起端：周期发
interval      = "4s"           # Timer() 的默认值
interval_from = "interval"     # 应答里可改周期（秒）
```

| kind | 方向 | 生成的方法 |
|---|---|---|
| `handle` | 对端发起 + 有 `resp` | `(ctx, req) (*pb.Ans, error)` |
| `notify` | 对端发起 + 无 `resp` | `(ctx, req) error` |
| `once` | 本端发起 | `(ctx) error`，连接建立后一次 |
| `periodic` | 本端发起 | `(ctx) error` + `Timer(task)` |

不写 `kind` 时按方向推导（接收端有 `resp` 即 `handle`、否则 `notify`）；
发起端不写则不生成方法。旧写法 `[route.trigger]` 仍然兼容。

本地周期任务用独立的表：

```toml
[[task]]
name     = "CleanCache"
interval = "10m"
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
func (h *Handler) Ping(ctx context.Context, req *pb.PingReq) (*pb.PingAns, error) {
    _ = ctx
    _ = req
    out := &pb.PingAns{}
    return out, nil
}
```

填业务时只改方法体：

```go
func (h *Handler) Ping(ctx context.Context, req *pb.PingReq) (*pb.PingAns, error) {
    out := &pb.PingAns{Seq: req.GetSeq(), Msg: "echo: " + req.GetMsg()}
    return out, nil
}
```

各文件职责：

| 文件 | 职责 | 谁维护 |
|---|---|---|
| `handler/handler.go` | `Handler` 结构体、`New`、`SetTimer` | 你（可加字段） |
| `handler/session.go` | 出站会话 `Send` / `SendNoReply` | 生成（覆盖） |
| `handler/z_handler.go` | 入站分发表 | 生成（覆盖） |
| `handler/z_tasks.go` | 任务名常量、`Once()`、`Tasks()` | 生成（覆盖） |
| `handler/timer.go` | 每条周期任务的默认间隔 | 你（首次生成） |
| `handler/<msg>.go` | 业务方法，一报文一文件 | 你 |
| `handler/<group>/<msg>.go` | 分组业务方法，`group` 决定目录 | 你 |
| `api.go` | 对外门面；有 `public` 路由时由生成器产出 | 生成或你 |

## 5. 跨服务调用

`services/A` **禁止**直接 import `services/B`（`prism check` 会拦截）。一律经 `gen/p`：

```go
p.Log.Info("...")
p.Cache.Set("k", "v")
p.EchoServer.Version()
```

`gen/p` 只声明纯接口，永不 import `services/*`，因此不存在循环依赖。

## 6. 出站：`h.Session`

业务方法第一个参数是标准 `context.Context`；依赖都在 `Handler` 上：

```go
// 发请求并等待应答（客户端）
func (h *Handler) Ping(ctx context.Context) error {
    var ans pb.PingAns
    return h.Session.Send(ctx, pb.CmdPing, &pb.PingReq{Ts: time.Now().Unix()}, &ans)
}

// 单向发送
func (h *Handler) Upload(ctx context.Context) error {
    return h.Session.SendNoReply(ctx, pb.CmdUpload, &pb.UploadReq{Payload: "..."})
}

// 服务端定向：第一个参数是 clientID
func (h *Handler) Kick(ctx context.Context, req *pb.KickReq) (*pb.KickAns, error) {
    _ = h.Session.SendNoReply(ctx, req.GetDeviceMac(), pb.CmdKicked, &pb.Kicked{Reason: req.GetReason()})
    return &pb.KickAns{Ok: true}, nil
}
```

| 能力 | 用法 |
|---|---|
| 请求-应答 | `h.Session.Send(ctx, cmd, req, ans)` |
| 单向 | `h.Session.SendNoReply(ctx, cmd, req)` |
| 定向（服务端） | `h.Session.Send(ctx, clientID, cmd, req, ans)` |
| 改周期 | `h.SetTimer(TaskPing, 10*time.Second)`（≤0 恢复 `Timer` 默认值） |
| 缓存 / 数据库 | `h.Cache` / `h.DB`（未启用对应契约时字段不存在） |

应答就是 `Send` 的返回值，没有额外回调。

> 长任务（OTA 下载、进度上报）直接把 `ctx` 交给 goroutine 即可：
> 断线后 `Send` 返回 `ErrOffline`，循环据此退出。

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
