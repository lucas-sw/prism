# Prism 架构

> 唯一有效的架构文档。与仓库代码保持一一对应。

## 定位

通用物联网通讯框架：**声明式 proto + 声明式 TOML** → `prism` CLI 生成协议胶水与
完整多服务工程 → 业务只在 `apps/<svc>/app.go` 写逻辑。

## L1–L7 核心通信分层

| 层 | 包 | 职责 | 边界 |
| --- | --- | --- | --- |
| L1 传输 | `pkg/net` | 字节流 ↔ 完整帧体，TCP 与内存传输 | 不认识命令号 |
| L2 分帧 | `pkg/frame` | 从帧体定位命令号与载荷，零拷贝 | 不 import protobuf |
| L3 会话 | `pkg/session` | 连接、身份绑定、请求/应答配对、有序关闭 | 不反序列化业务消息 |
| L4 交互 | `pkg/interaction` | `Context`、Pipeline、Egress、Scheduler、Hook | 不依赖装配与生成物 |
| L5 生成 | `cmd/protoc-gen-prism` | descriptor + TOML → 协议胶水 | 纯代码生成，不联网 |
| L6 装配 | `pkg/assembly` | 配置 + 生成物 → `Runtime`（`Build` 不联网） | 网络副作用只在 `Start` |
| L7 业务 | `apps/<svc>`、`internal/app` | 业务处理与进程级装配 | 只依赖 L6 与生成的协议包 |

约束：**L(n) 只依赖 L(n-1)**，`archtest` 用 `go list -deps` 断言。
`pkg/frame`、`pkg/session` 禁止 import protobuf（L2/L3 只处理字节）。

## 横向可选基础设施

`pkg/cache`、`pkg/db` 与通信栈**平行**，不是分层栈的一部分：

```
pkg/net → pkg/frame → pkg/session → pkg/interaction → pkg/assembly
                                                          ▲
      pkg/cache ──────────────────────────────────────────┤（仅 L6/L7 可用）
      pkg/db    ──────────────────────────────────────────┘
```

| 规则 | 断言 |
| --- | --- |
| L1–L5 严禁 import `pkg/cache`、`pkg/db` | `TestCoreStackDoesNotImportOptionalOrAssembly` |
| `pkg/cache`、`pkg/db` 严禁 import 通信核心 | `TestOptionalInfraHasNoReverseCoupling` |
| 两者均可独立复用（零框架耦合） | `TestCacheIsIsolated` / `TestDBIsIsolated` |

## 工程脚手架：`cmd/prism`

| 命令 | 作用 |
| --- | --- |
| `init <module>` | `go.mod` / `main.go` / `prism.toml` / `apps/` / `internal/p/api.go` |
| `add <svc> --role=… [--cache] [--proto <base>]` | 普通服务建 `apps/<svc>/{proto/,app.go}`；派生实例只建 `app.go` |
| `gen` | 扫描 `apps/*` + `prism.toml` → 生成协议胶水与全局装配 |
| `check` | 静态扫描 import，校验单向 DAG 与隔离红线 |

### Django 垂直切片目录

```text
<project>/
├── main.go                    [首次] app.MustRun(ctx)
├── prism.toml                 [首次] 运行期拓扑（端口/缓存/日志）
├── apps/                      业务区：目录即服务
│   ├── ceis/
│   │   ├── proto/
│   │   │   ├── ceis.proto     [手写] 消息定义
│   │   │   ├── ceis.toml      [手写] 角色 / 路由 / 缓存
│   │   │   ├── ceis.pb.go     [生成] protoc 消息
│   │   │   └── ceis_prism.go  [生成] 协议胶水（package ceispb）
│   │   └── app.go             [首次] 业务入口（Service/New/Handlers/OnStart/OnStop）
│   └── ogcp_backup/app.go     [首次] 同协议派生实例，无 proto/
└── internal/                  内核区
    ├── app/run.go             [100% 生成] 装配、启停时序、优雅退出
    └── p/
        ├── prism.go           [100% 生成] 全局只读门面 p.Log / p.Svc<Name>
        └── api.go             [首次] 跨服接口总览（按需声明 <Title>API）
```

### 单向依赖 DAG

```
main.go → internal/app → apps/<svc> → internal/p → apps/<svc>/proto
```

`prism check` 强制（违反即非零退出）：

1. `apps/<A>`（含子包）不得 import `apps/<B>` 业务包；**唯一白名单** `apps/<B>/proto`
2. `apps/<svc>` 不得反向 import `internal/app`
3. `apps/<svc>/proto` 只允许标准库、protobuf、`pkg/*`；禁止任何 `apps/*` 与 `internal/*`
4. `internal/p` 不得 import `apps/<svc>` 业务包或 `internal/app`，只允许 `apps/*/proto`

### 覆盖策略

| 类别 | 行为 |
| --- | --- |
| `main.go`、`prism.toml`、`apps/*/app.go`、`internal/p/api.go` | 仅首次生成，之后不覆盖 |
| `apps/*/proto/*.pb.go`、`*_prism.go`、`internal/p/prism.go`、`internal/app/run.go` | 每次覆盖，gofmt 后落盘 |
| 排序 | 协议与服务按名称字典序，产物稳定 |

## 跨服调用与门面

- 仅有 `internal/p` 中声明了 `<Title>API` 接口的服务，其句柄才生成 `API` 字段；
  未声明则零空壳，`internal/app` 装配时由 Go 编译器强校验实现。
- 生命周期钩子可选：`func initUser() error` / `var OnInit func() error`（同理 Close），
  `gen` 用 `go/ast` 感知，存在才调用。
- `Init` / `Close` 由 `initMu` 互斥保护，`Close` 后允许重新 `Init`（测试可重复启动）。

## 客户端重连

```toml
[services.ogcp]
dial = "127.0.0.1:19200"
reconnect = "100ms"   # "0" 关闭
```

1. **首次拨号失败不致命**：记录 Warn 后进入退避重连，直到对端就绪或 `ctx` 取消
2. 断线 → 退避重拨（×2，上限 5s）→ 拨通 → `OnReconnect` → 恢复周期任务
3. `internal/app` 启动顺序：先同步启动全部 server（监听就绪），再并发启动 client

## 观测

框架核心只做后端：`Blueprint.Hook` / `Runtime.Subscribe` 是唯一事件流，
默认实现输出 slog JSON；`Runtime.ToObserve()` 可暴露只读 JSON 状态。
面板与图表属工具层（`prismtt serve`），核心不含任何页面实现。

## 验证

```bash
go test ./... -race          # 全仓
go test ./archtest -v        # 分层/隔离红线
cd example/single-service && make test && make check
cd example/multi-service  && make test && make check && make regen
```
