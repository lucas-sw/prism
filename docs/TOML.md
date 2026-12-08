# TOML 关键字参考（V1）

> 一份 TOML 契约决定「这个服务是什么、说什么话、怎么说话」。`prism gen` 读它，
> 其余（目录、胶水、命令号表、任务调度）全部自动生成。

## 0. 文件类型

| 文件 | 作用 | 是否生成服务 |
|---|---|---|
| `*.server.toml` | 含 `listen`，本端监听 | 是 |
| `*.client.toml` | 含 `dial`，本端拨号 | 是 |
| `*.spec.toml` | 无端点，纯契约片段，供 `use` 复用 | 否 |

**铁律：1 个含 `listen` 或 `dial` 的 TOML = 1 个服务。**
不含端点的文件不会被生成任何东西，只能被别的文件 `use`。

## 1. 顶层键（8 个）

| 键 | 类型 | 默认 | 作用 | 影响产物 |
|---|---|---|---|---|
| `name` | string | 由文件名推导 | 服务名，同时是 Go 包名 | `services/<name>/`、`gen/boot/<name>/` |
| `use` | string | 空 | 复用一份 `*.spec.toml`（**只支持 1 层**） | 合并进来的指标与路由 |
| `listen` | string | 空 | `tcp://host:port` / `udp://host:port`，本端监听 | `gen/boot/<name>/run.go` 的 Listen |
| `dial` | string | 空 | 同上，本端拨号 | `gen/boot/<name>/run.go` 的 Dial |
| `reconnect` | duration | `2s` | 客户端断线重拨间隔 | 重拨循环 |
| `timeout` | duration | `5s` | 发起请求的默认超时 | `assembly.Config.Protocol.Timeout` |
| `proto` | string | 同 stem 的 `.proto` | 协议文件（相对当前 TOML） | `gen/pb/<group>/` |
| `codec` | string 或 table | `cmd16` | 线格式，见 §2 | `gen/boot/<name>/codec.go` |

细节：

- **`name` 推导**：文件名去掉 `.toml`，`.` 和 `-` 换成 `_`。
  `device.server.toml` → `device_server`；必须能当 Go 标识符。
- **`listen` / `dial` 二选一**，同时写会直接报错；都不写则是纯契约文件。
  省略 scheme 时按 `tcp://` 处理。
- **`proto` 推导**：`echo.server.toml` 默认找 `echo.server.proto`。
  想共用一份协议时显式写 `proto = "echo.proto"`（`prism init` 就是这么生成的）。
- **`use` 的合并顺序**：先套 spec 的 `codec` 与 `[[route]]`，再用本文件的
  `codec` 覆盖；`proto` 以本文件为准。spec 里**禁止**出现 `use` / `listen` / `dial`。

## 2. `codec`：三种线格式

```toml
codec = "cmd16"          # 简写
```

```toml
[codec]
type = "envelope"
msg  = "Packet"          # envelope 必填：带 oneof 的信封消息名
```

| `type` | 帧格式 | 命令号来源 | 额外键 |
|---|---|---|---|
| `cmd16` | `[2B len][1B cmd][proto]` | 帧首 1 字节 | 无 |
| `cmd32` | `[4B len][2B cmd][4B seq][proto]` | 帧首 2 字节，带流水号 | 无 |
| `envelope` | `[2B len][Packet{oneof}]` | oneof 分支字段号 | `msg` |

- `cmd16` / `cmd32` **不接受任何 `[codec]` 额外键**，写了会报错。
- `cmd32` 的命令号上限是 2 字节（`0xFFFF`），超出报错。
- `envelope` 的 `req_cmd` / `resp_cmd` 可以省略：命令号由 `.proto` 里 oneof 的
  字段号回填。显式写了也会被字段号覆盖，**以 `.proto` 为准**。
- 换线格式只改这一行，`prism gen` 会重算命令号表与配对表。

## 3. `[cache]`：服务级内存缓存

| 键 | 类型 | 默认 | 作用 |
|---|---|---|---|
| `enabled` | bool | `false` | 是否给本服务注入 `cache.Store` |
| `shards` | int | `32` | 分片数 |
| `ttl` | duration | `0`（不过期） | 默认过期时间 |
| `max_entries` | int | `0`（不限） | 单实例条目上限 |

只生成**装配**：`services/<name>/store/store.go` 里的 `Store.Cache` 字段。
键怎么命名、何时失效、穿透怎么办，全是业务代码的事。

## 4. `[db]`：服务级 SQLite 数据层

| 键 | 类型 | 默认 | 作用 |
|---|---|---|---|
| `enabled` | bool | `false` | 是否给本服务注入 `*db.DB` |
| `dsn` | string | `data/<name>.db` | 数据库文件路径 |
| `log_sql` | bool | `false` | 是否逐条打印 SQL |
| `slow_threshold` | duration | `200ms` | 慢查询阈值 |
| `busy_timeout` | duration | `5s` | 锁等待超时 |
| `max_read_conns` | int | `0`（按 CPU） | 读连接池上限 |

未启用 `[db]` 时，生成的 `Store` 里**根本没有 `DB` 字段**——写代码时就不会误用。

## 5. `[[route]]`：一条路由 = 一个方法

| 键 | 类型 | 默认 | 作用 |
|---|---|---|---|
| `from` | string | 必填 | 谁发起：`client` / `server` |
| `req` | string | 必填 | 请求消息名（`.proto` 里必须存在） |
| `resp` | string | 空 | 应答消息名；省略即单向通知 |
| `req_cmd` | int | 由 codec 决定 | 请求命令号，如 `0x01` |
| `resp_cmd` | int | 由 codec 决定 | 应答命令号；**无 `resp` 时禁止写** |
| `bind` | string | 空 | 登录绑定的身份字段，**只能 `from = "client"`** |
| `bind_method` | string | `To` + 字段名 | 覆盖 reqctx 上的身份方法名 |
| `group` | string | 空 | 业务分组：方法落在 `handler/<group>/<方法名>.go`；不写则平铺 |
| `public` | bool | `false` | 生成对外 API，其他服务经 `p.<Svc>` 调用；**只能标在接收端** |
| `trigger` | table | 空 | 发送时机，仅发起端可用，见下 |

细节：

- **方法名固定**：`req` 去掉 `Req` 后缀（`CheckOTAReq` → `CheckOTA`），
  与报文严格 1:1，**不再有 `name` 键**。
- **`bind`**：收到该请求时，把消息里的这个字段当作连接身份注册进去。
  `bind = "device_mac"` → 生成 `ctx.ToDeviceMac()`；服务端用
  `ctx.To("dev-1").Send(...)` 定向推送。
- **`bind_method`**：只想改方法名、不改绑定字段时用，例如
  `bind = "devicemac"` + `bind_method = "ToDeviceMac"`。
- **`trigger`**：子表，两个键可叠加——

  | 键 | 含义 |
  |---|---|
  | `login_after` | 登录成功后延迟多久发第一包；**每次登录/重连都重新计时** |
  | `interval` | 之后每多久发一次；不写表示只发一次 |

  ```toml
  [route.trigger]
  login_after = "5s"
  interval    = "30s"
  ```

  写在接收端永远不会触发，生成期直接报错。

## 6. 四种业务模型 × 可用键

模型由「谁发起」×「要不要回」决定：

| 模型 | 触发条件（本端视角） | `resp` | `trigger` | handler 签名 |
|---|---|---|---|---|
| `send-recv` | `from` = 本端 + 有 `resp` | 有 | ✓ | 无（结果走 `OnReply`） |
| `send-only` | `from` = 本端 + 无 `resp` | 无 | ✓ | 无（结果走 `OnReply`） |
| `recv-send` | `from` = 对端 + 有 `resp` | 有 | ✗ | `(ctx, req) (*pb.Ans, error)` |
| `recv-only` | `from` = 对端 + 无 `resp` | 无 | ✗ | `(ctx, req) error` |

`bind` 两端都能用：发送端据此写入运行时身份，接收端据此登记。

## 7. 校验规则速查

`prism gen` / `prism check` 会在生成前把下面这些都拦下来：

| 报错关键字 | 触发条件 |
|---|---|
| `listen 与 dial 不能同时出现` | 两个端点都写了 |
| `不支持的 scheme` | 不是 `tcp://` / `udp://` |
| `未知顶层键` | 拼错的键；提示里会列出全部可用键 |
| `未知路由键` | `[[route]]` 下标了不存在的键 |
| `没有任何 [[route]]` | 端点文件里一条路由都没写 |
| `from = ... 非法` | 不是 `client` / `server` |
| `第 N 条缺少 req` | 没写 `req` |
| `请求消息重复` / `方法名重复` / `命令号重复` | 同一服务内冲突 |
| `声明了 resp_cmd 但省略了 resp` | 单向通知写了回包命令号 |
| `trigger 只能挂在发起端` | 定时路由写在了接收端 |
| `声明了 bind 但 from = ...` | 绑定路由不是客户端发起 |
| `未知编解码器` | `codec` 不是 cmd16 / cmd32 / envelope |
| `超出 2 字节上限` | `cmd32` 下命令号 > `0xFFFF` |
| `缺少 msg` / `找不到信封消息` | `envelope` 配置不全 |
| `只支持 1 层继承` | spec 文件里又写了 `use` |
| `服务名 ... 重复` | 两个 TOML 推导出同一个 `name` |
| `都监听 ...` | 两个 server 抢同一个 `scheme://addr` |

## 8. 完整示例

`proto/device/device.proto`（节选）：

```proto
syntax = "proto3";
package device;

message LoginReq  { string device_mac = 1; }
message LoginAns  { bool   ok         = 1; }
message ReportReq { string payload    = 1; }
message ReportAns { bool   ok         = 1; }
message PushNotify { string text      = 1; }
```

`proto/device/device.server.toml`：

```toml
# 服务端：listen 决定角色
name    = "device_server"
listen  = "tcp://0.0.0.0:9000"
proto   = "device.proto"
codec   = "cmd16"
timeout = "3s"

[cache]
enabled = true
shards  = 16
ttl     = "10m"

[db]
enabled = true
dsn     = "data/device.db"

# 对端发起、要回：recv-send
[[route]]
from     = "client"
req      = "LoginReq"
resp     = "LoginAns"
req_cmd  = 0x01
resp_cmd = 0x81
bind     = "device_mac"          # 生成 ctx.ToDeviceMac()
group    = "session"             # → handler/session/login.go

[[route]]
from     = "client"
req      = "ReportReq"
resp     = "ReportAns"
req_cmd  = 0x02
resp_cmd = 0x82
public   = true                  # 生成 api.go，其他服务可经 p.DeviceServer.Report 调用

[[route]]
from     = "server"
req      = "PushNotify"          # 本端发起、不回：send-only
req_cmd  = 0x03

[route.trigger]
interval    = "30s"              # 每 30 秒推一次
```

`proto/device/device.client.toml`：

```toml
name      = "device_client"
dial      = "tcp://127.0.0.1:9000"
proto     = "device.proto"
codec     = "cmd16"
reconnect = "2s"
timeout   = "5s"

[[route]]
from     = "client"
req      = "LoginReq"
resp     = "LoginAns"
req_cmd  = 0x01
resp_cmd = 0x81
bind     = "device_mac"
group    = "session"             # → handler/session/login.go

[[route]]
from     = "client"
req      = "ReportReq"
resp     = "ReportAns"
req_cmd  = 0x02
resp_cmd = 0x82

[route.trigger]
login_after = "5s"               # 登录后 5s 首包
interval    = "10s"              # 之后每 10 秒一次
```

同一份 `.proto`，两端各写一份 TOML。**两端的命令号必须自己对齐**：框架按各自
TOML 生成各自的命令号表，不做跨服务交叉校验，写错了要到运行时才会暴露。

## 9. `prism.toml`（运行时配置，V1 已不需要）

框架里还留着 `pkg/assembly` 的 `prism.toml` 运行时配置（`[service]` / `[protocol]` /
`[log]` / `[ui]` / `[cache]` / `[db]`），但 **V1 生成的工程不再读取它**：
`gen/boot/<name>/run.go` 直接在 Go 代码里构造 `assembly.Config`。

只有手工用 `assembly.Build` 装配、不跑 `prism gen` 的场景才需要它。新工程请忽略这一节。
