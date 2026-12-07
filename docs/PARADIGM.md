# Prism 工程范式（N 个 service 单进程装配）

> 本文是**目标范式**的唯一依据。可直接运行的示例见 [USAGE.md](USAGE.md)，逐文件清单见 [LAYOUT.md](LAYOUT.md)。实现以本文为准；与旧布局的差异见文末「迁移」。

## 1. 定位

一个 **project** 只做一件事：**把 N 个 service 装配进同一个进程**。

- 进程只有一个入口 `main.go`，启动时拉起全部 service；
- 工程根目录不放业务代码，只有装配（`bootstrap/`）与配置（`config/`、`prism.toml`）；
- 业务只存在于 `apps/<app>/internal/service/<group>/`。

## 2. 根目录

```text
<project>/
├── go.mod
│
├── contracts/                     ★ 输入：人写的契约（唯一事实来源）
│   └── <group>/
│       ├── <group>.proto          文件名 = group 名
│       ├── <group>.server.toml
│       └── <group>.client.toml
│
├── internal/
│   ├── pb/<group>/                ★ 生成物：消息代码，package <group>pb
│   │   ├── <group>.pb.go
│   │   └── [server|client/]<group>_prism.go   双端时胶水拆子包
│   └── common/                    [首次] consts / vars / errors / utils
│
└── apps/<app>/                    ★ 产物：数量 = 服务数 N
    ├── main.go                    [首次] 极薄入口，只调 internal/bootstrap.Run
    ├── api/                       [按需自建] 跨服强类型契约（其他 app 只依赖它）
    └── internal/                  [生成] 本 app 私有包树
        ├── bootstrap/run.go       装配入口
        ├── controller/<group>/    接入层
        ├── outbound/<group>/      出站代理
        ├── service/<group>/       业务实现（仅首次）
        ├── gen/p/                 本 app 全局门面
        └── api.go / app_gen.go / app.go
```

关键解耦：**`internal/pb/` 按协议生成，`apps/<app>/internal/` 按服务生成**，
同一份协议可被 server 端与 client 端复用。
**`go_package` 无需手写**——`prism gen` 用 `--go_opt=M` 注入 `<module>/internal/pb/<group>;<group>pb`。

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
│   └── <group>/    [生成] 消息转发与编排：校验 → 转换 → 调 1..N 个 service
└── service/
    └── <group>/    [用户·首次] 业务实现；不依赖 proto 与 interaction.Context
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

### 各层职责与边界

借鉴 GoFrame 的分层思路，但保留 prism 的 proto 驱动特性：

| 层 | 职责 | 允许 | 禁止 |
| --- | --- | --- | --- |
| **`controller/<group>/`** | **消息转发与编排**：接收解码后的 proto 消息 → 参数校验 → 转换 → 调用 1..N 个 `service` → 组装 proto 响应 | 校验、转换、编排多个 service、错误码映射 | 写业务规则、碰 DB、跨 group 直接调用 |
| **`service/<group>/`** | **业务实现**：用户自己的模块，可再拆多文件/子包 | 任意业务逻辑、调 `pkg/*`（cache/db）、调用其他 app 的 `API` | import `controller`、依赖 `interaction.Context`、依赖 proto 消息（建议） |
| **`api.go`** | 对本 app 外部的**契约**：interface + DTO | 只放接口与数据结构 | 放实现 |
| **`app_gen.go`** | 机械装配 | 构造、注入、注册 | 业务逻辑 |
| **`app.go`** | 生命周期 | `API()/Start()/Stop()`、自定义依赖 | 编排 |

关键约束：**`service` 层不依赖框架的 `interaction.Context`**，只接收标准 `context.Context` 与普通参数。这样业务逻辑可以脱离协议单测：

```go
// controller/<group>/controller.go（生成器所有，薄转发）
func (c *Controller) ReportReq(ctx *interaction.Context, req *devicepb.ReportReq) (*devicepb.ReportAns, error) {
    // 1. 入参校验（协议层职责）
    if req.GetDeviceId() == "" {
        return &devicepb.ReportAns{Accepted: false, Reason: "device_id 为空"}, nil
    }
    // 2. 转成业务层的普通参数
    res, err := c.svc.Report(ctx.Ctx(), req.GetDeviceId(), req.GetTempC())
    // 3. 业务结果 → 协议响应
    if err != nil {
        return nil, err
    }
    return &devicepb.ReportAns{Accepted: res.Accepted, Reason: res.Reason}, nil
}
```

```go
// service/<group>/service.go（用户所有，纯业务）
type Service struct{ /* 用户自定义依赖 */ }

func (s *Service) Report(ctx context.Context, deviceID string, tempC float64) (Result, error) {
    // 这里不出现 proto、不出现 interaction.Context，可直接单测
}
```

### controller 组合多个 service（编排）

一个 controller 方法可以编排本 app 内多个 group 的 service：

```go
// controller/telemetry/controller.go
func (c *Controller) ReportReq(ctx *interaction.Context, req *devicepb.ReportReq) (*devicepb.ReportAns, error) {
    // 落地存储 + 触发规则 + 通知另一个 app
    if err := c.telemetry.Save(ctx.Ctx(), req.GetDeviceId(), req.GetTempC()); err != nil {
        return nil, err
    }
    if res, err := c.rule.Check(ctx.Ctx(), req.GetDeviceId(), req.GetTempC()); err == nil && res.Alert {
        _ = c.deps.Apps.Notifier.API()... // 跨 app 通过 Deps 注入的契约调用
    }
    return &devicepb.ReportAns{Accepted: true}, nil
}
```

这是 controller 作为**编排层**的价值：协议细节止步于此，下游 service 只认业务参数。

### 与 GoFrame 的对照

| GoFrame | prism 对应 | 说明 |
| --- | --- | --- |
| `api/`（接口 + 入参出参） | `api.go` + `internal/pb/<group>/` | 入参出参由 proto 承担，不重复定义 |
| `controller/` | `controller/<group>/` | 同为薄转发，语义一致 |
| `service/`（接口） + `logic/`（实现） | **合并为 `service/<group>/`** | 我们是单团队单服务，接口层收益低；需要接口时用户在 service 内自建 |
| `model/` | 用户按需在 `service/<group>/` 内自建 | 不预生成空抽屉 |
| `dao/` | 用户按需 + `pkg/db` | 同上 |

> 差异点：GoFrame 的 `service` 是接口、`logic` 是实现；prism 直接让 `service` 承载实现，少一层样板。若后续需要 mock，在 `service/<group>/` 内自行抽象接口即可。

## 4. 契约文件规范（`config/*.toml`）

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `proto` | ✅ | 协议路径，**相对本 TOML 所在目录**解析，与执行 cwd 无关 |
| `target` | client 必填 | 连接的 server app 名；决定拨号地址与启动顺序 |
| `app` | ✅ | 输出目录名 → `apps/<app>/` |
| `type` | ✅ | `client` \| `server`；**不靠文件名推断** |
| `port` | ✅ | 全局 `(type, port)` 唯一 |
| `depends` | 否 | 依赖的其他 app 名；决定注入与启动顺序 |
| `[[group]]` | ✅ | 至少一个；`name` 决定四层目录 |

```toml
# config/echo.server.prism.toml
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

全部通过才落盘，失败不留半成品。第 11 条在**运行期**（`assembly.Config.Validate`）校验——
`client_id` 是部署期身份，同一份代码可能部署多个实例，不宜固化进契约。

**关于最小运行单元**：没有 `bind_field` 就无法绑定对端身份，因此 server 端协议
必须声明恰好一条登录命令。这条规则在**生成期**拦截，而不是等到编译期才报
`undefined: LoginCmd`——错误信息形如：

```
[gen:minimal-unit] echo.proto: 声明了 server 角色但没有 bind_field，无法绑定对端身份
  -> Hint: 给登录命令加 bind_field = "<LoginReq 中的 string 字段>"
```

| # | 校验 | 失败示例 |
| --- | --- | --- |
| 1 | `app` 名唯一 | 两份 TOML 都写 `app = "gateway"` |
| 2 | `(type, port)` 唯一 | 两个 server 都用 19400 |
| 3 | `proto` 存在 | `proto = "nope.proto"` |
| 4 | 每份 `proto` 至少被一个 TOML 引用 | 孤儿协议 → 告警 |
| 5 | `depends` 指向存在的 app | `depends = ["typo"]` |
| 6 | `depends` 无环 | `A→B→A` |
| 7 | 每个 TOML 至少一个 group | `[[group]]` 缺失 |
| 8 | **server 角色必须恰好一条 `bind_field` 命令** | 没有登录命令 / 两条都声明了 bind |
| 9 | bind 命令必须由 `client` 发起 | `initiator = "server"` 却写了 `bind_field` |
| 10 | `periodic` 命令必须由 `client` 发起 | 周期任务只装配到 client 端，写在 server 发起命令上会静默失效 |
| 11 | **client 角色必须声明 `client_id`** | 空身份会导致对端无法绑定、`To()` 找不到 peer |
| 12 | **协议必须是 proto3**（语义互斥，非版本下限） | proto2 标量带 presence → `*string`；生成代码按 proto3 取值会编译失败 |

## 6.1 版本策略：只定下限，不锁上限

框架**只声明最低要求**，更高版本必须同样可用（CI 用 `1.21` + `stable` 矩阵验证）。

| 项 | 要求 | 性质 |
| --- | --- | --- |
| Go | ≥ 1.21 | 下限（`log/slog` 自 1.21 引入） |
| protoc | ≥ 3.3 | 下限（`--go_opt` 自 3.3 引入，实测 3.2 及以下必然失败） |
| protoc | ≥ 33.0 | **推荐**（protobuf 官方维护窗口，见 version-support） |
| protoc-gen-go | ≥ v1.31.0 | 下限 |
| `.proto` 语法 | **仅 proto3** | **互斥选项**，不是下限 |

proto3 不是「更新版本的 proto2」：proto2 的标量字段带 presence（Go 类型 `*string`），
proto3 默认无 presence（`string`）。生成代码按 proto3 语义直接取值，故 proto2 产物无法编译。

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
| 协议产物 | 每个 app 一份 `apps/<svc>/proto/` | `internal/pb/<group>/` 共享一份 |
| 双端 | 同目录两份 TOML（server/client） | 一等公民 |
| 组合根 | `apps/<app>/internal/bootstrap/run.go` | `bootstrap/` |
| 全局门面 | `apps/<app>/internal/gen/p`（`p.Log`/`p.SvcX`） | `deps_gen.go` 显式注入 |
| 公共桶 | `internal/common` | 删除 |
| controller / service | 单文件 / 不生成 | 按 group 四层 |
| `internal/` | 3 个包 | 不再存在 |

## 10. 实现进度

| # | 项 | 状态 |
| --- | --- | --- |
| 1 | IR 收敛 + 死键清理（`[protocol]`/`[log]` 段、`RuntimeDefaults`、`cache.default_ttl` 等） | ✅ 完成 |
| 2 | `config/` 多 TOML 解析 + §6 全部校验（含拓扑排序与环检测） | ✅ 完成（`prism config check`） |
| 3 | `internal/pb/` 共享产物 + `apps/<app>/internal/` 四层生成 | ✅ 已完成（单二进制 + 整对象透传） |
| 4 | `bootstrap/` 组合根与 `Deps` 注入 | ❌ 未实现（仍用 `apps/<app>/internal/bootstrap` + `p` 全局门面） |
| 5 | §7 增量删除规则 | ❌ 未实现 |
| 6 | Quick Start 重写 | ✅ 完成（`docs/USAGE.md` 0/1/2/3 结构） |

### 第 2 项的使用方式

```bash
prism config check            # 校验 config/ 下的契约
prism config check -dir cfg   # 指定目录
```

校验项：单份契约字段合法性、app 名唯一、`(type, port)` 唯一、proto 文件存在、
client 的 `target` 指向已声明的 server、`depends` 指向已声明的 app、`depends` 无环。
通过时还会输出拓扑排序后的启动顺序。

> 目前 `config/` 只做**校验与编排**，尚未驱动生成；生成仍读 `apps/<svc>/proto/<svc>.toml`。
