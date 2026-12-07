# Prism 工程范式（N 个 service 单进程装配）

> 本文是**目标范式**的唯一依据。实现以本文为准；与旧布局的差异见文末「迁移」。

## 1. 定位

一个 **project** 只做一件事：**把 N 个 service 装配进同一个进程**。

- 进程只有一个入口 `main.go`，启动时拉起全部 service；
- 工程根目录不放业务代码，只有装配（`bootstrap/`）与配置（`config/`、`prism.toml`）；
- 业务只存在于 `apps/<app>/service/<group>/`。

## 2. 根目录

```text
<project>/
├── go.mod
├── main.go                        [生成·首次] 仅调用 bootstrap.Run(ctx)
├── prism.toml                     [用户] 运行期配置：日志 / 地址覆盖 / 缓存
│
├── config/                        ★ 输入：人写的契约
│   ├── <proto>.proto              一份协议一份定义
│   ├── <app>.server.toml          一个 app 一份契约
│   └── <app>.client.toml
│
├── protocol/                      ★ 产物：按协议共享，数量 = 协议数 M
│   └── <proto>/
│       ├── <proto>.pb.go
│       └── <proto>_prism.go
│
├── apps/                          ★ 产物：数量 = 服务数 N
│   └── <app>/                     四层结构，见 §3
│
└── bootstrap/                     ★ 组合根：唯一知道全部 app 的地方
    ├── run.go
    └── deps.go
```

关键解耦：**`protocol/` 按协议数 M 生成，`apps/` 按服务数 N 生成**，同一份协议可被多个 app 复用（server 端 + client 端）。

> 每个阶段的**逐文件完整清单**（init 后 / 写完契约 / gen 后 / 单 app 展开 / 所有权速查 / 命名约定）
> 见 [LAYOUT.md](LAYOUT.md)。

## 3. `apps/<app>/` 四层

```text
apps/<app>/
├── app.go          [用户·首次] 生命周期（API/Start/Stop）与自定义依赖
├── app_gen.go      [生成] 机械装配：构造各 group 的 service 与 controller
├── api.go          [生成] 对外强类型 interface + impler（组合各 group controller）
├── deps_gen.go     [生成] 本 app 需要的跨服契约（由 depends 决定）
├── controller/
│   └── <group>/    [生成] 协议入口、参数适配与校验，调用 service/<group>
└── service/
    └── <group>/    [用户·首次] 业务实现；空实现必须返回「未实现」错误
```

### 所有权与生成规则

| 文件 | 所有者 | 重复 gen 时 |
| --- | --- | --- |
| `controller/<group>/` | 生成器 | 每次覆盖 |
| `api.go` | 生成器 | 每次覆盖 |
| `app_gen.go` | 生成器 | 每次覆盖 |
| `deps_gen.go` | 生成器 | 每次覆盖 |
| `service/<group>/` | 用户 | **仅首次**生成空实现；新增方法只补缺失函数，绝不覆盖已有实现 |
| `app.go` | 用户 | **仅首次**生成；之后不再改动 |

### `group` 全链路不变量

某份 TOML 定义 N 个 group，则生成结果必须同时满足：

1. `controller/` 下有且仅有这 N 个 group；
2. `service/` 下有且仅有这 N 个 group，且每个方法都有空实现；
3. `api.go` 的 interface 与 impler 完整组合这 N 个 group；
4. `app_gen.go` 完整构造并注册这 N 个 group。

## 4. 契约文件规范（`config/*.toml`）

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `proto` | ✅ | 协议路径，**相对本 TOML 所在目录**解析，与执行 cwd 无关 |
| `app` | ✅ | 输出目录名 → `apps/<app>/` |
| `type` | ✅ | `client` \| `server`；**不靠文件名推断** |
| `port` | ✅ | 全局 `(type, port)` 唯一 |
| `depends` | 否 | 依赖的其他 app 名；决定注入与启动顺序 |
| `[[group]]` | ✅ | 至少一个；`name` 决定四层目录 |

```toml
# config/collector.server.toml
proto   = "telemetry.proto"
app     = "collector"
type    = "server"
port    = 19401
depends = ["gateway-cli"]

[[group]]
name = "telemetry"

[[group]]
name = "session"
```

## 5. 依赖声明与启动编排

N 个服务必须有显式依赖，否则会出现「A 启动时调用 B，B 尚未就绪」。

| 机制 | 说明 |
| --- | --- |
| 拓扑排序 | `bootstrap/run.go` 按 `depends` 顺序 Start，Stop 时逆序 |
| 环检测 | `A→B→A` 在**生成期**报错，输出环上的 app 链 |
| 精确注入 | app 的 `Deps` 只含 `depends` 声明的 API；注入未声明的直接编译失败 |

```go
// apps/collector/deps_gen.go（生成）
type Deps struct {
    Log  *slog.Logger
    Apps struct {
        GatewayCLI *gatewaycli.API   // 仅 depends 声明的
    }
}
```

**无全局变量**：不存在 `p.SvcX` 这类服务定位器，app 之间不互相 import 业务包。

## 6. 写文件前的一次性校验

全部通过才落盘，失败不留半成品：

| # | 校验 | 失败示例 |
| --- | --- | --- |
| 1 | `app` 名唯一 | 两份 TOML 都写 `app = "gateway"` |
| 2 | `(type, port)` 唯一 | 两个 server 都用 19400 |
| 3 | `proto` 存在 | `proto = "nope.proto"` |
| 4 | 每份 `proto` 至少被一个 TOML 引用 | 孤儿协议 → 告警 |
| 5 | `depends` 指向存在的 app | `depends = ["typo"]` |
| 6 | `depends` 无环 | `A→B→A` |
| 7 | 每个 TOML 至少一个 group | `[[group]]` 缺失 |

## 7. 增量生成规则

以 `apps/<app>/` 为边界：

| 操作 | 行为 |
| --- | --- |
| 无改动重复 gen | 完全幂等，零 diff |
| 新增 group | 生成 `controller/<g>/`、`service/<g>/`（空实现），更新 `api.go`、`app_gen.go` |
| 新增方法 | 更新 controller、api.go；service 只补缺失函数 |
| 修改签名 | 更新 controller、api.go；保留 service，靠编译错误定位 |
| 删除方法/group | 清理生成物；**保留 `service/<g>/` 用户代码**并明确告警 |
| 删除某份 TOML | 提示 `apps/<app>` 已失去配置来源，不自动删用户目录 |
| 失败 | 原子性：不留下半成品 |

终端需输出变更摘要：新增 / 更新 / 删除 / 保留 / 需人工处理。

## 8. 运行期配置 `prism.toml`

```toml
[log]
level = "info"

[apps.gateway]
listen = "127.0.0.1:19400"

[apps.gateway-cli]
dial      = "127.0.0.1:19400"
client_id = "gw-001"
reconnect = "1s"
```

- 契约里的 `port` 是**默认值**，`prism.toml` 可覆盖（运维改端口无需重新生成）；
- `prism gen` 只为缺失的 app 追加段落，不覆盖已有值。

## 9. 迁移（旧布局 → 新范式）

| 项 | 旧 | 新 |
| --- | --- | --- |
| 契约位置 | `apps/<svc>/proto/<svc>.{proto,toml}` | `config/<proto>.proto` + `config/<app>.{type}.toml` |
| 协议产物 | 每个 app 一份 `apps/<svc>/proto/` | `protocol/<proto>/` 共享一份 |
| 双端 | 派生实例 `prism add --proto` | 两份 TOML（server/client）一等公民 |
| 组合根 | `internal/gen/app/run.go` | `bootstrap/` |
| 全局门面 | `internal/gen/p`（`p.Log`/`p.SvcX`） | `deps_gen.go` 显式注入 |
| 公共桶 | `internal/common` | 删除 |
| controller / service | 单文件 / 不生成 | 按 group 四层 |
| `internal/` | 3 个包 | 不再存在 |

## 10. 待实现清单

1. IR 收敛 + 死键清理（`[protocol]`/`[log]` 段、`RuntimeDefaults`、`cache.default_ttl` 等）
2. `config/` 多 TOML 解析 + §6 全部校验（含拓扑排序与环检测）
3. `protocol/` 共享产物 + `apps/<app>/` 四层生成
4. `bootstrap/` 组合根与 `Deps` 注入
5. §7 增量删除规则
6. Quick Start 重写
