<div align="center">

<img src="docs/logo.png" width="88" height="88" alt="Prism">

# Prism

**声明式 Protobuf 双端协议框架：一份 `.proto` + 一份 TOML 契约，生成双端胶水与可运行工程。**

[![Go](https://img.shields.io/badge/go-1.21%2B-00ADD8)](https://go.dev)
[![License](https://img.shields.io/github/license/lucas-sw/prism)](LICENSE)

[使用手册](docs/USAGE.md) · [English](README.md)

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
| **报文按分组装配** | 一个 `.proto` 一个包：`gen/pb/<group>/`，同名消息跨组不冲突 |
| **三种收发模式** | 请求-应答、单向通知（单发不回）、服务端周期推送（只收不发） |
| **服务级资源** | `[cache]` / `[db]` 按服务装配，每服务一份实例，经 `reqctx` 注入 handler |
| **零循环依赖** | `services/A` 禁止 import `services/B`，跨服务只经 `gen/p` 的 `p.<Service>` |

## 契约

```toml
name   = "device_server"          # 服务名（= services/<name>/ 与 Go 包名）
listen = "tcp://127.0.0.1:19700"  # 或 dial，二者只能有一个

[cache]                           # 可选：服务级缓存
enabled = true
shards  = 8
ttl     = "10m"

[db]                              # 可选：服务级数据库（未启用不生成 db 代码）
enabled = true
dsn     = "data/device.db"

[[route]]
handler    = "session"            # 归属文件：handler/session.go；不写则 default
from       = "client"
req        = "LoginReq"
resp       = "LoginAns"           # 省略 resp 即单向通知，不回包
req_cmd    = 0x01
resp_cmd   = 0x81
name       = "Login"
bind       = "mac"                # key：用哪个字段做设备身份
bind_value = "aa:bb:cc:dd:ee:01"  # value：客户端发送时填入该字段
interval   = "2s"                 # 周期发送（仅发起端）
```

## 工程结构

```text
proto/<group>/                 *.proto + *.{server,client}.toml + 可选 *.spec.toml（手写）
gen/pb/<group>/                消息代码 + 命令号常量（生成）
gen/p/                         p.Log 与跨服务门面 p.<Service>（生成）
gen/boot/<service>/            编解码装配、启停编排、周期任务（生成）
services/<service>/            手写，只首次生成骨架
├── api.go                     对外契约（其他服务经 p.<Service> 调用）
├── reqctx/reqctx.go           请求上下文：内嵌 interaction.Context + Store + To
├── store/store.go             服务独占的 cache / db
└── handler/
    ├── z_handler.go           统一注册实现：Handlers() 分发表（每次覆盖）
    ├── lifecycle.go           OnStart / OnStop / OnOnline / OnOffline
    ├── <file>.go              业务方法，按契约 handler 键拆分
    └── default.go             未写 handler 键的路由
main.go                        入口，只调用 boot.MustRun(ctx)
```

## 三种收发模式

```go
// ① 请求-应答：handler 返回应答
func (h *Handler) Login(ctx *reqctx.ReqCtx, req *pb.LoginReq) (*pb.LoginAns, error)

// ② 单向通知（单发不回）：契约省略 resp，handler 无返回值
func (h *Handler) OnNotify(ctx *reqctx.ReqCtx, req *pb.NotifyReq) error

// ③ 只收不发：服务端周期推送，客户端只有 handler，无任何发送代码
func (h *Handler) OnPush(ctx *reqctx.ReqCtx, req *pb.PushNotify) error
```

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
    // 定向发给指定终端（需该终端先 bind 完成身份注册）
    _ = ctx.To("device_client-001").Send(pb.CmdPush, body)
    return &pb.ReportAns{Ok: true}, nil
}
```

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
