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
│   ├── gateway.server.prism.toml                         [用户]  app=gateway      type=server port=19400
│   ├── gateway-cli.client.prism.toml                     [用户]  app=gateway-cli  type=client port=19500
│   ├── collector.server.prism.toml                       [用户]  app=collector    type=server port=19401
│   └── collector-cli.client.prism.toml                   [用户]  app=collector-cli type=client port=19501
│
├── internal/pb/                                  ← 数量 = 协议数 M = 2
│   ├── device/
│   │   ├── device.pb.go                            [产物] package devicepb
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
└── （装配入口在 apps/<app>/internal/bootstrap/run.go，不再有根级 bootstrap/）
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

**展开到方法级**（两侧的职责差异）：

```text
apps/collector/
├── controller/                       # 生成器所有：消息转发与编排，薄
│   └── telemetry/
│       └── controller.go             # 校验 → 转换 → 调 1..N 个 service → 组装响应
└── service/                          # 用户所有：业务实现，可自由拆文件
    └── telemetry/
        ├── service.go                # [首次] 生成：type Service + 各方法空实现（返回未实现错误）
        ├── report.go                 # [用户] 自建：把 ReportReq 的业务拆到这里
        └── store.go                  # [用户] 自建：本 group 私有的存储辅助
```

**`controller` 只做转发（生成，用户不写）**：

```go
// apps/collector/controller/telemetry/controller.go
func (c *Controller) ReportReq(ctx *interaction.Context, req *collectorpb.ReportReq) (*collectorpb.ReportAns, error) {
    if req.GetDeviceId() == "" {                       // 协议层校验
        return &collectorpb.ReportAns{Accepted: false, Reason: "device_id 为空"}, nil
    }
    res, err := c.svc.Report(ctx.Ctx(), req.GetDeviceId(), req.GetTempC())  // 交给业务
    if err != nil {
        return nil, err
    }
    return &collectorpb.ReportAns{Accepted: res.Accepted, Reason: res.Reason}, nil
}
```

**`service` 是纯业务（用户写，不认识 proto 与 interaction）**：

```go
// apps/collector/service/telemetry/service.go
type Service struct{ store *Store }

func (s *Service) Report(ctx context.Context, deviceID string, tempC float64) (Result, error) {
    if tempC > 200 {
        return Result{Accepted: false, Reason: "温度超出量程"}, nil
    }
    return Result{Accepted: true}, s.store.Save(ctx, deviceID, tempC)
}
```

> 这样 controller 是「协议 → 业务」的唯一转换点，service 可脱离协议单测。
> 一个 controller 方法也可以编排本 app 的多个 service（如 `telemetry.Save` + `rule.Check`）。

## 3. 阶段一：`prism init` 之后

```bash
prism init demo -m example.com/demo
```

```text
demo/
├── go.mod
├── main.go                      # 只调 app.MustRun(ctx)
├── contracts/                     # 空目录（等你写契约）
├── apps/                        # 空目录（gen 产出）
└── internal/
    └── common/                  # consts / vars / errors / utils
```

此时工程**还不能编译**（`main.go` 引用尚未生成的 `apps/<app>/internal/bootstrap`），这是预期行为。

## 4. 阶段二：写完契约（尚未 gen）

```text
demo/
├── contracts/
│   └── device/
│       ├── device.proto
│       ├── device.server.toml
│       └── device.client.toml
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
│   ├── device.server.prism.toml
│   └── device.client.prism.toml
│
├── internal/pb/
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
| `internal/pb/**` | 生成器 | 每次覆盖 | ❌ |
| `apps/<app>/internal/controller/**` | 生成器 | 每次覆盖 | ❌ |
| `apps/<app>/internal/api.go` | 生成器 | 每次覆盖 | ❌ |
| `apps/<app>/internal/app_gen.go` | 生成器 | 每次覆盖 | ❌ |
| `apps/<app>/deps_gen.go` | 生成器 | 每次覆盖 | ❌ |
| `apps/<app>/internal/app.go` | **用户** | 仅首次 | ✅ |
| `apps/<app>/internal/service/**` | **用户** | 仅首次（只补缺失方法） | ✅ |
| `bootstrap/**` | 生成器 | 每次覆盖 | ❌ |

## 7. 命名约定

| 对象 | 规则 | 示例 |
| --- | --- | --- |
| 协议文件 | `<proto>.proto`，放 `config/` | `device.proto` |
| 契约文件 | `<app>.<type>.toml`，`type ∈ {server, client}` | `gateway.server.prism.toml` |
| 协议产物目录 | 取 `.proto` 文件名（不含扩展名） | `internal/pb/device/` |
| app 目录 | 由 TOML 的 `app` 字段决定，**非文件名** | `app = "collector"` → `apps/collector/` |
| group 目录 | 取 `[[group]] name`，小写下划线 | `name = "session"` → `controller/session/` |
| 跨服契约类型 | `apps/<app>/internal/api.go` 中的 `API` | `gatewaycli.API` |

> 注意：`.prism.toml` 的文件名只是约定，**类型一律以 TOML 内的 `type` 字段为准**，不靠文件名推断。
