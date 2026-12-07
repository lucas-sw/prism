# Prism 架构

> 唯一有效的架构文档。与仓库代码保持一一对应。

## 定位

通用物联网通讯框架：**声明式 proto + 声明式 TOML** → `prism` CLI 生成协议胶水与
完整多服务工程 → 业务只在 `apps/<svc>/{controller,service,utils}` 写逻辑。

## L1–L7 核心通信分层

| 层 | 包 | 职责 | 边界 |
| --- | --- | --- | --- |
| L1 传输 | `pkg/net` | 字节流 ↔ 完整帧体，TCP 与内存传输 | 不认识命令号 |
| L2 分帧 | `pkg/frame` | 从帧体定位命令号与载荷，零拷贝 | 不 import protobuf |
| L3 会话 | `pkg/session` | 连接、身份绑定、请求/应答配对、有序关闭 | 不反序列化业务消息 |
| L4 交互 | `pkg/interaction` | `Context`、Pipeline、Egress、Scheduler、Hook | 不依赖装配与生成物 |
| L5 生成 | `internal/gen`（由 `cmd/prism gen` 进程内调用） | descriptor + `contracts/` 契约 → 协议胶水与装配层 | 纯代码生成，不联网、不起子进程 |
| L6 装配 | `pkg/assembly` | 配置 + 生成物 → `Runtime`（`Build` 不联网） | 网络副作用只在 `Start` |
| L7 业务 | `apps/<svc>`、`apps/<app>/internal/bootstrap` | 业务处理与进程级装配 | 只依赖 L6 与生成的协议包 |

约束：**L(n) 只依赖 L(n-1)**，`archtest` 用 `go list -deps` 断言；
`pkg/frame`、`pkg/session` 禁止 import protobuf（L2/L3 只处理字节）。

## 横向可选基础设施

`pkg/cache`、`pkg/db` 与通信栈**平行**，不是分层栈的一部分：

| 规则 | 断言 |
| --- | --- |
| L1–L5 严禁 import `pkg/cache`、`pkg/db` | `TestCoreStackDoesNotImportOptionalOrAssembly` |
| `pkg/cache`、`pkg/db` 严禁 import 通信核心 | `TestOptionalInfraHasNoReverseCoupling` |
| 两者均可独立复用（零框架耦合） | `TestCacheIsIsolated` / `TestDBIsIsolated` |

## 工程脚手架：`cmd/prism`

| 命令 | 作用 |
| --- | --- |
| `init <module>` | `go.mod` / `main.go` / `prism.toml` / `internal/common/*` |
| `add <svc> --role=… [--cache] [--proto <base>]` | 建 `apps/<svc>/{app.go,controller/,proto/}`；派生实例无 `proto/`（角色不同则生成对侧专属胶水） |
| `gen` | 扫描 → 协议胶水 → `internal/gen` 装配层 → 隔离检查 |
| `check` | 静态扫描 import，校验单向 DAG 与 5 条隔离红线 |

生成器分三段：**扫描建模**（`project.go`/`astapi.go`）→ **模板渲染**
（`templates/*.tmpl` + `text/template`）→ **幂等落盘**（`write.go`：
`writeIfChanged` / `writeIfMissing`）。单文件保持 ≤250 行。

## 工程目录（Django 垂直切片 + 人机分离）

```text
<project>/
├── main.go                     # 入口：仅调用 apps/<app>/internal/bootstrap.Run(ctx)
├── prism.toml                  # 拓扑、端口、重连、缓存、日志
│
├── apps/                       # 一个目录 = 一个自包含服务
│   ├── <svc>/
│   │   ├── app.go              # 极薄装配壳（≤30 行：service + controller + 生命周期）
│   │   ├── proto/              # 协议契约与就近胶水（.proto/.toml + .pb.go/_prism.go）
│   │   ├── controller/         # 协议入站层（按业务拆 login.go / report.go / api.go）
│   │   ├── api/                # [按需] 跨服契约：package api, type API interface
│   │   ├── service/            # [按需] 重业务引擎子包（如 service/telemetry/）
│   │   └── utils/              # [按需] 本服私有工具
│   └── <alias>/                # 同协议派生实例：只有 app.go + controller/，无 proto/
│
└── internal/
    ├── common/                 # [手写] 全局基座：consts/vars/errors/utils
    └── gen/                    # [100% 机生] rm -rf 后可完整重建
        ├── p/prism.go          # 全局门面 p.Log / p.Svc<Name>
        └── app/run.go          # 全局装配、启停时序与优雅退出
```

**强约束**

1. `internal/gen/` 纯机生：无任何手写文件与扫描钩子，`rm -rf internal/gen && prism gen` 无损重建；
2. 不预生成空抽屉：`api/`、`service/`、`utils/` 由开发者按需自建；
3. 跨服接口自动发现：`gen` 扫描 `apps/<svc>/api/*.go`，存在 `type API interface`
   才在句柄生成 `API <svc>api.API` 字段并注入 `inst.Controller`（由 Go 编译器强校验）。

## 单向依赖 DAG

```text
main.go ─▶ apps/<app>/internal/bootstrap ─▶ apps/<svc>/** ─▶ apps/<app>/internal/gen/p ─▶ apps/<svc>/{proto,api}
                                    │                                     │
                                    └──────────▶ internal/common ◀────────┘
```

`prism check` 强制 5 条红线（违反即非零退出）：

| # | 规则 |
| --- | --- |
| 1 | `internal/common` 不得 import `apps/*` 或 `internal/gen/*` |
| 2 | `apps/<svc>/proto` 只允许标准库、protobuf、`pkg/*` 与其他 `apps/*/proto` |
| 3 | `apps/<svc>/api` 不得 import `internal/gen/*` 或 `apps/*` 业务包（允许 `apps/*/proto`、`internal/common`） |
| 4 | `apps/<svc>` 业务层不得 import `apps/<app>/internal/bootstrap` 或其他服务业务包；跨服白名单 `apps/<other>/{proto,api}`；同服子包互引放行 |
| 5 | `apps/<app>/internal/gen/p` 不得 import `apps/<app>/internal/bootstrap` 或 `apps/*` 业务包（放行 `proto`/`api`） |

## 覆盖策略

| 类别 | 行为 |
| --- | --- |
| `internal/gen/**` | 每次覆盖；内容一致则跳过（不改 mtime） |
| `main.go`、`prism.toml`、`internal/common/*`、`apps/*/app.go`、`controller/*` | 仅首次生成，之后不覆盖 |
| 排序 | 协议与服务按名称字典序，产物稳定 |

## 跨服协作

- 跨服发协议包：`p.Svc<Target>.Out.*`；
- 跨服读写缓存：`p.Svc<Target>.Cache`（目标服务在 `prism.toml` 开启 `cache`）；
- 跨服业务方法：`apps/<svc>/api.API` → `p.Svc<Target>.API`（controller 实现，可委托 `service/` 引擎）；
- 日志统一 `p.Log`；生命周期钩子由 `app.go` 的 `OnStart/OnStop` 承载。

## 客户端重连

```toml
[services.ogcp]
dial = "127.0.0.1:19200"
reconnect = "100ms"   # "0" 关闭
```

1. **首次拨号失败不致命**：Warn 后进入退避重连，直到对端就绪或 `ctx` 取消；
2. 断线退避（×2，上限 5s）→ 拨通 → `OnReconnect` → 恢复周期任务；
3. `apps/<app>/internal/bootstrap` 启动顺序：先同步启动全部 server，再并发启动 client。

## 观测

框架核心只做后端：`Blueprint.Hook` / `Runtime.Subscribe` 是唯一事件流，
默认输出 slog JSON；`Runtime.ToObserve()` 可暴露只读 JSON 状态。
面板与图表属工具层（`prismtt serve`），核心不含任何页面实现。

## 验证

```bash
go test ./... -race          # 全仓
go test ./archtest -v        # 分层/隔离红线
cd example/single-service && make build && make check
cd example/multi-service  && make build && make check && make regen
```
