# Demo：echo 双服务（一个进程）

> 这是 prism 交付给用户的**最小可运行示例**。
> 用户只写 3 个文件，`prism gen` + `prism run` 后，两个 service 在同一进程里跑起来并互通。

## 1. 用户要写的全部内容

```text
echo-demo/
├── go.mod                     # prism init 生成
├── main.go                    # prism init 生成
├── prism.toml                 # prism init 生成（可改日志级别）
└── config/
    ├── echo.proto             # ① 协议定义
    ├── echo.server.prism.toml # ② 服务端契约
    └── echo.client.prism.toml # ③ 客户端契约
```

### ① `config/echo.proto`

```proto
syntax = "proto3";

package echo;

option go_package = "example.com/echo-demo/protocol/echo;echopb";

// 请求：带一段文本
message EchoReq {
  string payload = 1;
}

// 应答：原样返回
message EchoAns {
  string payload = 1;
  uint64 server_ms = 2;
}
```

### ② `config/echo.server.prism.toml`

```toml
proto = "echo.proto"
app   = "echo-server"
type  = "server"
port  = 19400

[[group]]
name = "echo"
```

### ③ `config/echo.client.prism.toml`

```toml
proto  = "echo.proto"
app    = "echo-client"
type   = "client"
port   = 19400            # 连接目标端口 = echo-server 的监听端口
target = "echo-server"    # 目标 app（决定启动顺序与拨号地址）

[[group]]
name = "echo"
```

> 文件名的 `.prism.toml` 后缀只是约定，**类型一律以 TOML 内的 `type` 为准**。

## 2. 执行

```bash
prism gen      # 生成 protocol/ + apps/ + bootstrap/
prism run      # 启动进程：两个 service 一起跑
```

## 3. `prism gen` 产出

```text
echo-demo/
├── config/{echo.proto, echo.server.prism.toml, echo.client.prism.toml}
│
├── protocol/
│   └── echo/
│       ├── echo.pb.go                    # 消息
│       └── echo_prism.go                 # codec + Out 句柄 + Handler 接口
│
├── apps/
│   ├── echo-server/
│   │   ├── app.go                        # [首次] 生命周期
│   │   ├── app_gen.go                    # [生成] 装配
│   │   ├── api.go                        # [生成] 对外契约
│   │   ├── deps_gen.go                   # [生成] 依赖（无跨 app 依赖）
│   │   ├── controller/
│   │   │   └── echo/controller.go        # [生成] 转发
│   │   └── service/
│   │       └── echo/service.go           # [首次] 业务（空实现）
│   └── echo-client/
│       ├── app.go
│       ├── app_gen.go
│       ├── api.go
│       ├── deps_gen.go                   # 注入了 echo-server 的连接句柄
│       └── service/
│           └── echo/service.go           # [首次] 业务（demo 里已填好 echo 调用）
│
└── bootstrap/
    ├── run.go                            # 先启 server，再启 client
    └── deps.go
```

## 4. 用户唯一要看的两个文件

**服务端业务**（`apps/echo-server/service/echo/service.go`）：

```go
package echo

import (
    "context"
    "time"
)

type Service struct{}

type Result struct {
    Payload  string
    ServerMs uint64
}

func New() *Service { return &Service{} }

// Echo 原样返回文本。生成的空实现返回「未实现」错误，用户按需替换。
func (s *Service) Echo(ctx context.Context, payload string) (Result, error) {
    return Result{Payload: payload, ServerMs: uint64(time.Now().UnixMilli())}, nil
}
```

**客户端业务**（`apps/echo-client/service/echo/service.go`）：

```go
package echo

import (
    "context"
    "log/slog"
    "time"

    echopb "example.com/echo-demo/protocol/echo"
)

type Service struct{ out *echopb.ClientService } // 由 app_gen.go 注入

func New(out *echopb.ClientService) *Service { return &Service{out: out} }

// Run 每秒发一次 echo，验证往返。
func (s *Service) Run(ctx context.Context) {
    t := time.NewTicker(time.Second)
    defer t.Stop()
    for {
        select {
        case <-ctx.Done():
            return
        case <-t.C:
            ans, err := s.out.Echo().EchoReq(ctx, &echopb.EchoReq{Payload: "ping"})
            if err != nil {
                slog.Warn("echo 失败", "err", err)
                continue
            }
            slog.Info("echo 往返", "sent", "ping", "got", ans.GetPayload(), "server_ms", ans.GetServerMs())
        }
    }
}
```

## 5. `prism run` 的预期输出

```json
{"level":"INFO","msg":"bootstrap","apps":["echo-server","echo-client"],"order":"echo-server → echo-client"}
{"level":"INFO","msg":"app.start","app":"echo-server","type":"server","listen":"127.0.0.1:19400"}
{"level":"INFO","msg":"app.start","app":"echo-client","type":"client","target":"echo-server","dial":"127.0.0.1:19400"}
{"level":"INFO","msg":"echo 往返","sent":"ping","got":"ping","server_ms":1765000000123}
{"level":"INFO","msg":"echo 往返","sent":"ping","got":"ping","server_ms":1765000001124}
```

**两个 service 在同一个进程里**：

| service | 类型 | 端口 | 行为 |
| --- | --- | --- | --- |
| `echo-server` | server | 监听 `19400` | 收到 `EchoReq` → 调 service → 回 `EchoAns` |
| `echo-client` | client | **不监听**，主动拨号到 `19400` | 每秒发一次 echo，打印往返结果 |

> 注意：prism 的 `client` 是**拨号方**，不占监听端口；服务端下发的命令复用同一条连接，不需要额外端口。
> 若需要「两端都监听」的对等通信，那是两个 `type = "server"` 的 app，各自 `port` 不同。

## 6. 一次调用的完整链路

```text
echo-client/service/echo.Run
   │  s.out.Echo().EchoReq(ctx, req)          ← 生成代码：序列化 + (cmd=0x10, seq)
   ▼
Egress.Call ──► 写帧 ──► TCP 127.0.0.1:19400
                              │
echo-server                    ▼
   controller/echo/controller.go  EchoReq(ctx, req)
      │  校验 payload
      ▼
   service/echo/service.go  Echo(ctx, payload)
      │  业务处理
      ▼
   返回 EchoAns ──► codec 编码 ──► 写帧(cmd=0x90) ──► client 收到
```

## 7. 加一个 group 会怎样

在 `config/echo.server.prism.toml` 里追加：

```toml
[[group]]
name = "stat"
```

`config/echo.proto` 里加消息与命令（`group = "stat"`），再次 `prism gen`：

- 新增 `apps/echo-server/controller/stat/`、`apps/echo-server/service/stat/`（空实现）
- 更新 `api.go`、`app_gen.go`
- **`service/echo/` 里用户已写的业务代码不受影响**
