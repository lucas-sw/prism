<div align="center">

<img src="docs/logo.png" width="88" height="88" alt="Prism">

# Prism

**声明式 Protobuf 双端协议框架：一份 `.proto` + 一份 TOML 契约，生成双端胶水与可运行工程。**

[![Go](https://img.shields.io/badge/go-1.21%2B-00ADD8)](https://go.dev)
[![License](https://img.shields.io/github/license/lucas-sw/prism)](LICENSE)

[使用手册](docs/USAGE.md) · [TOML 关键字](docs/TOML.md) · [核心模型](docs/MODELS.md) · [整体分层](docs/OVERALL-LAYERS.md) · [生成工程](docs/GENERATED-PROJECT.md) · [生成器](docs/GENERATE.md)

</div>

---

# Quickstart

## 环境

- Go 1.21+
- `protoc`
- `protoc-gen-go`

## 从源码构建 CLI

```bash
git clone git@github.com:lucas-sw/prism.git
cd prism
make cli
export PATH="$PWD/.bin:$PATH"

# 检查工具链
prism doctor
```

## 创建并运行一个双端工程

```bash
prism init demo
cd demo && prism gen
go mod tidy && go run .
```

应该看到双端在同一进程内跑通：

```json
{"level":"INFO","msg":"listen","role":"server","addr":"127.0.0.1:19700"}
{"level":"INFO","msg":"dial","role":"client","addr":"127.0.0.1:19700","client_id":"echo_client-001"}
```

生成后的目录：

```text
demo/
├── proto/echo/              TOML / proto / SQL
├── internal/pb/echo/        消息与命令号
├── internal/boot/           服务装配
├── app/common/              进程级公共设施
├── services/echo_server/    业务 Handler
├── services/echo_client/    业务 Handler
└── main.go
```

下一步：

- 写业务：`services/<svc>/handler/<msg>.go`
- 改契约：`proto/<group>/*.toml`
- 重生成：`prism gen`
- 检查红线：`prism check`

---

# 1. 为什么有 TOML

`.proto` 只能描述**消息长什么样**：

```proto
message PingReq  { int64 ts = 1; }
message PingAns  { int64 ts = 1; }
```

它不回答下面这些问题：

- 这个服务是监听端还是拨号端？
- 监听/拨号地址是什么？
- 哪个方向发 `PingReq`？
- `PingReq` 的应答是 `PingAns` 还是别的消息？
- 命令号是多少？
- 这条路由是收+回、只收、一次、周期，还是按需推送？
- 登录身份从哪个字段取？
- 这个服务要不要缓存、数据库、文件代理？
- 线格式是 `cmd16`、`cmd32`，还是私有协议？

这些信息如果写进 Go 代码，会变成：

- 每个服务重复写装配代码；
- 命令号和配对关系散落；
- 生成器和业务代码互相猜；
- 修改协议时容易漏改；
- 无法在生成阶段统一校验。

TOML 的作用就是：**把“服务是什么、怎么通信、有哪些能力”变成可校验的契约。**

```text
proto  = 消息定义
TOML   = 服务行为契约
SQL    = 数据表定义
Go     = 业务实现
```

一份 TOML 对应一个服务：

```toml
name   = "echo_server"
listen = "tcp://127.0.0.1:19700"
proto  = "echo.proto"
codec  = "cmd16"
```

`prism gen` 读它，生成：

- 服务装配；
- 编解码；
- 路由分发；
- 生命周期；
- 业务骨架；
- 可选能力接线。

所以 TOML 不是“额外配置”，而是**框架的输入语言**。

---

# 2. 如何看待 TOML 驱动模型

## 2.1 它不是运行时配置

TOML 在 **generate 阶段**被消费：

```text
TOML + proto + SQL
        │
        ▼
      ir.Build
        │
        ▼
    emitters
        │
        ▼
生成物 + 业务骨架
```

运行时不读 TOML。

也就是说：

```text
TOML 决定生成什么
Go 决定运行什么
```

## 2.2 它是声明式契约

TOML 只描述“要什么”，不描述“怎么做”。

例如：

```toml
[[route]]
from     = "client"
req      = "LoginReq"
resp     = "LoginAns"
req_cmd  = 0x01
resp_cmd = 0x81
kind     = "once"
bind     = "device_mac"
```

生成器据此知道：

- 客户端发 `LoginReq`；
- 服务端回 `LoginAns`；
- 命令号是 `0x01` / `0x81`；
- 连接建立后执行一次；
- 从 `device_mac` 字段取身份。

业务只写：

```go
func (h *Handler) Login(ctx context.Context, req *pb.LoginReq) (*pb.LoginAns, error) {
    // 业务逻辑
}
```

## 2.3 它驱动的是“胶水”，不是业务

生成物和业务代码的边界：

```text
internal/pb/           消息与命令号            生成
internal/boot/         装配 / 路由 / 启停       生成
app/                   跨服务纯接口             生成
services/<svc>/handler/z_*.go   分发 / 会话 / 任务  生成
services/<svc>/handler/<msg>.go 业务方法          手写
```

原则：

- `z_` 前缀：每次覆盖，不要改；
- 非 `z_`：首次生成后归业务；
- `internal/`：生成器管理；
- `services/`：业务为主。

## 2.4 它让生成物可丢弃、可重建

TOML 和 proto 是事实来源，生成物可以随时删掉：

```bash
rm -rf internal app
prism gen
```

业务文件不动，胶水重新生成。

这就是“声明式驱动”的价值：

```text
契约稳定
生成物可替换
业务代码独立
```

---

# 3. 如何用关键字告诉框架

## 3.1 最小契约

```toml
name   = "echo_server"
listen = "tcp://127.0.0.1:19700"
proto  = "echo.proto"
codec  = "cmd16"

[[route]]
from     = "client"
req      = "PingReq"
resp     = "PingAns"
req_cmd  = 0x01
resp_cmd = 0x81
kind     = "handle"
```

## 3.2 服务身份与端点

| 关键字 | 含义 |
|---|---|
| `name` | 服务名，同时是 `services/<name>/` 与 Go 包名 |
| `listen` | 监听地址，服务端 |
| `dial` | 拨号地址，客户端 |
| `reconnect` | 客户端重连间隔 |
| `timeout` | Call 默认超时 |
| `lease` | 空闲租约，超时判定离线 |
| `order` | 多服务启动顺序 |
| `use` | 复用纯契约 `.spec.toml`，只允许一层 |
| `proto` | 协议文件 |
| `codec` | `cmd16` / `cmd32` / `custom` |

规则：

```text
listen 与 dial 二选一
1 个 TOML = 1 个服务
spec 只做复用，不产生端点
```

## 3.3 路由

```toml
[[route]]
from     = "client"
req      = "LoginReq"
resp     = "LoginAns"
req_cmd  = 0x01
resp_cmd = 0x81
kind     = "once"
bind     = "device_mac"
public   = true
```

| 关键字 | 含义 |
|---|---|
| `from` | 请求从哪端来：`client` / `server` |
| `req` | 请求消息 |
| `resp` | 应答消息，可省略表示无应答 |
| `req_cmd` | 请求命令号 |
| `resp_cmd` | 应答命令号 |
| `kind` | `handle` / `notify` / `once` / `periodic` / `emit` |
| `interval` | `periodic` 默认周期 |
| `bind` | 登录绑定字段（如 `device_mac`） |
| `public` | 暴露到 `app` 跨服务门面 |

五种形态：

| kind | 生成什么 |
|---|---|
| `handle` | 收请求、回调 handler、回响应 |
| `notify` | 只收，不响应 |
| `once` | 连接建立后执行一次（通常登录） |
| `periodic` | 周期任务，可 `SetTimer` 改周期 |
| `emit` | 只生成发送方法，业务按需推送 |

## 3.4 本地任务

```toml
[[task]]
name     = "cleanup"
interval = "1h"
```

生成一个只吃 `context.Context` 的本地周期方法。

## 3.5 可选能力

```toml
[cache]
enabled = true
shards  = 8
ttl     = "10m"

[db]
enabled = true

[httpproxy]
enabled           = true
listen_addr       = "0.0.0.0:8080"
download_base_url = "http://192.168.1.10:8080"
oss_origins       = ["https://bucket.oss-cn-hangzhou.aliyuncs.com"]
cache_dir         = "/tools/repos"
max_size_mb       = 4096
```

| 关键字 | 生成 |
|---|---|
| `[cache]` | `services/<svc>/cache` 单例 |
| `[db]` | `services/<svc>/db` 单例 + migrations |
| `[httpproxy]` | 随服务启动的边缘文件代理 |

收到完整 OSS 地址时，在下发前调用 `httpproxy.Proxy().ProxyURL(rawURL, peer.LocalAddr())`。设备请求转换后的地址时，代理才会回源或读取缓存。多源站别名、`ca_dir` 和缓存布局见[文件代理说明](pkg/httpproxy/README.md)。

## 3.6 错误会尽早暴露

这些情况在 `prism gen` / `prism check` 阶段报错：

```text
listen 与 dial 同时存在
route 缺少 req_cmd
resp 存在但没有 resp_cmd
bind 字段不存在
public 路由定义冲突
services/A import services/B
```

完整关键字见 [docs/TOML.md](docs/TOML.md)。

---

# 4. 框架架构

## 4.1 三个平面

Prism 不是一条 L1–L7，而是三个平面：

```text
① 构建时
   cmd/prism
     → internal/generate
        → ir / codec / emitter / sink

② 运行时
   main
     → boot
     → pkg/assembly
     → pkg/interaction
     → pkg/session
     → pkg/wire
     → pkg/net

③ 生成工程
   proto
     → internal/pb
     → services/handler
     → services/api.go
     → app
     → internal/boot
     → main
```

旁路：

```text
横切：trace → log → observe
可选：cache / db / jobs / httpproxy
```

## 4.2 运行时分层

从底层往上：

```text
R1  pkg/net            TCP / UDP / FrameIO
R2  pkg/wire           Frame / Codec
R3  pkg/session        连接 / 身份 / 配对 / lease
R4  pkg/interaction    消息 / Pipeline / Hook / Egress
R5  pkg/assembly       运行时组合根
R6  boot / handler     生成装配 + 业务
```

每层只依赖下层：

```text
net ← wire ← session ← interaction ← assembly
```

`pkg/assembly` 是唯一允许知道所有运行时层的组合根。

## 4.3 生成工程分层

```text
G0  proto/
G1  internal/pb/
G2  services/<svc>/handler/
G3  services/<svc>/api.go
G4  app/
G5  internal/boot/<svc>/
G6  internal/boot/
G7  main.go
```

职责：

| 层 | 职责 |
|---|---|
| `proto` | 契约唯一事实来源 |
| `internal/pb` | 消息与命令号 |
| `handler` | 业务实现 |
| `api.go` | 服务对外能力 |
| `app` | 跨服务纯接口 |
| `internal/boot/<svc>` | 单服务装配 |
| `internal/boot` | 全进程装配 |
| `main.go` | 信号与入口 |

## 4.4 依赖铁律

```text
构建时 ↛ 运行时
运行时 ↛ 构建时
可选   ↛ 核心
public ↛ internal
server ↛ driver
driver ↛ server
handler ↛ boot
services ↛ services
app ↛ services
```

`archtest` 用 `go list -deps` 断言这些红线。

## 4.5 生成物与业务代码

```text
internal/       生成器管理，可重建
app/            生成器管理，可重建
services/       业务为主
  handler/z_*   生成，覆盖
  handler/*.go  业务，首建
```

---

# 下一步

- 关键字全表：[docs/TOML.md](docs/TOML.md)
- 使用手册：[docs/USAGE.md](docs/USAGE.md)
- 整体分层：[docs/OVERALL-LAYERS.md](docs/OVERALL-LAYERS.md)
- 生成工程架构：[docs/GENERATED-PROJECT.md](docs/GENERATED-PROJECT.md)
- 核心模型：消息发送 / 多服务隔离 / 多协议：[docs/MODELS.md](docs/MODELS.md)
- 生成器实现：[docs/GENERATE.md](docs/GENERATE.md)
