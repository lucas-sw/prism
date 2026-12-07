# 目录结构（完整清单）

> 本文是 [PARADIGM.md](PARADIGM.md) 的目录部分展开，逐阶段列出**每一个文件**。
> 标记：`[生成]` 每次覆盖 · `[首次]` 仅首次生成 · `[用户]` 人写 · `[产物]` 生成物

## 1. 全景示例（N = 4 个 service，M = 2 份协议）

```text
demo/
├── go.mod                                          [首次]
├── main.go                                         [首次]
├── prism.toml                                      [用户]
│
├── config/
│   ├── device.proto                                [用户]  协议 1
│   ├── telemetry.proto                             [用户]  协议 2
│   ├── gateway.server.toml                         [用户]  app=gateway      type=server port=19400
│   ├── gateway-cli.client.toml                     [用户]  app=gateway-cli  type=client port=19500
│   ├── collector.server.toml                       [用户]  app=collector    type=server port=19401
│   └── collector-cli.client.toml                   [用户]  app=collector-cli type=client port=19501
│
├── protocol/                                     ← 数量 = 协议数 M = 2
│   ├── device/
│   │   ├── device.pb.go                            [产物]
│   │   └── device_prism.go                         [产物]
│   └── telemetry/
│       ├── telemetry.pb.go                         [产物]
│       └── telemetry_prism.go                      [产物]
│
├── apps/                                         ← 数量 = 服务数 N = 4
│   ├── gateway/
│   ├── gateway-cli/
│   ├── collector/
│   └── collector-cli/
│
└── bootstrap/
    ├── run.go                                      [生成]
    └── deps.go                                     [生成]
```

## 2. 单个 app 展开（以 `apps/collector/` 为例，含 2 个 group）

```text
apps/collector/
├── app.go                                          [首次] 生命周期：API()/Start()/Stop()
├── app_gen.go                                      [生成] 机械装配
├── api.go                                          [生成] 对外 interface + impler
├── deps_gen.go                                     [生成] 依赖注入结构
├── controller/
│   ├── session/
│   │   └── controller.go                           [生成]
│   └── telemetry/
│       └── controller.go                           [生成]
└── service/
    ├── session/
    │   └── service.go                              [首次] 空实现，返回「未实现」错误
    └── telemetry/
        └── service.go                              [首次]
```

**展开到方法级**（service 侧，用户扩展点）：

```text
apps/collector/
└── service/
    └── telemetry/
        ├── service.go        # [首次] 生成：type Service struct{} + 各方法空实现
        ├── report.go         # [用户] 自建：把 ReportReq 的实现拆到这里
        └── store.go          # [用户] 自建：本 group 私有的存储辅助
```

## 3. 阶段一：`prism init` 之后

```text
demo/
├── go.mod
├── main.go                      # 只调 bootstrap.Run(ctx)
├── prism.toml                   # [log] level
├── config/                      # 空目录（等你写契约）
├── apps/                        # 空目录（gen 产出）
└── bootstrap/                   # 空目录（gen 产出）
```

此时工程**还不能编译**（`main.go` 引用尚未生成的 `bootstrap`），这是预期行为。

## 4. 阶段二：写完契约（尚未 gen）

```text
demo/
├── config/
│   ├── device.proto
│   ├── device.server.toml
│   └── device.client.toml
└── …（其余同上）
```

## 5. 阶段三：`prism gen` 之后

以最小闭环（1 协议 + 2 端）为例，`gen` 一次性产出：

```text
demo/
├── go.mod
├── main.go
├── prism.toml
│
├── config/
│   ├── device.proto
│   ├── device.server.toml
│   └── device.client.toml
│
├── protocol/
│   └── device/
│       ├── device.pb.go
│       └── device_prism.go
│
├── apps/
│   ├── gateway/                                  # server 端
│   │   ├── app.go
│   │   ├── app_gen.go
│   │   ├── api.go
│   │   ├── deps_gen.go
│   │   ├── controller/
│   │   │   ├── session/controller.go
│   │   │   └── telemetry/controller.go
│   │   └── service/
│   │       ├── session/service.go
│   │       └── telemetry/service.go
│   └── gateway-cli/                              # client 端
│       ├── app.go
│       ├── app_gen.go
│       ├── api.go
│       ├── deps_gen.go
│       ├── controller/                           # client 也有入站（如服务端下发）
│       │   └── order/controller.go
│       └── service/
│           └── order/service.go
│
└── bootstrap/
    ├── run.go
    └── deps.go
```

**此时工程可编译、可运行**，业务方法都是空实现（返回「未实现」）。

## 6. 文件所有权速查

| 路径 | 所有者 | 重复 gen | 用户可否手改 |
| --- | --- | --- | --- |
| `config/*.proto` | 用户 | 不碰 | ✅ |
| `config/*.toml` | 用户 | 不碰 | ✅ |
| `prism.toml` | 用户 | 只追加缺失的 `[apps.*]` | ✅ |
| `main.go` | 生成器 | 仅首次 | ⚠️ 一般不需要 |
| `protocol/**` | 生成器 | 每次覆盖 | ❌ |
| `apps/<app>/controller/**` | 生成器 | 每次覆盖 | ❌ |
| `apps/<app>/api.go` | 生成器 | 每次覆盖 | ❌ |
| `apps/<app>/app_gen.go` | 生成器 | 每次覆盖 | ❌ |
| `apps/<app>/deps_gen.go` | 生成器 | 每次覆盖 | ❌ |
| `apps/<app>/app.go` | **用户** | 仅首次 | ✅ |
| `apps/<app>/service/**` | **用户** | 仅首次（只补缺失方法） | ✅ |
| `bootstrap/**` | 生成器 | 每次覆盖 | ❌ |

## 7. 命名约定

| 对象 | 规则 | 示例 |
| --- | --- | --- |
| 协议文件 | `<proto>.proto`，放 `config/` | `device.proto` |
| 契约文件 | `<app>.<type>.toml`，`type ∈ {server, client}` | `gateway.server.toml` |
| 协议产物目录 | 取 `.proto` 文件名（不含扩展名） | `protocol/device/` |
| app 目录 | 由 TOML 的 `app` 字段决定，**非文件名** | `app = "collector"` → `apps/collector/` |
| group 目录 | 取 `[[group]] name`，小写下划线 | `name = "session"` → `controller/session/` |
| 跨服契约类型 | `apps/<app>/api.go` 中的 `API` | `gatewaycli.API` |

> 注意：`<app>.<type>.toml` 的文件名只是约定，**类型一律以 TOML 内的 `type` 字段为准**，不靠文件名推断。
