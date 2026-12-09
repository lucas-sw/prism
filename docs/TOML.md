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

## 1. 顶层键（9 个）

| 键 | 类型 | 默认 | 作用 | 影响产物 |
|---|---|---|---|---|
| `name` | string | 由文件名推导 | 服务名，同时是 Go 包名 | `services/<name>/`、`app/boot/<name>/` |
| `use` | string | 空 | 复用一份 `*.spec.toml`（**只支持 1 层**） | 合并进来的指标与路由 |
| `listen` | string | 空 | `tcp://host:port` / `udp://host:port`，本端监听 | `app/boot/<name>/run.go` 的 Listen |
| `dial` | string | 空 | 同上，本端拨号 | `app/boot/<name>/run.go` 的 Dial |
| `reconnect` | duration | `2s` | 客户端断线重拨间隔 | 重拨循环 |
| `timeout` | duration | `5s` | 发起请求的默认超时 | `assembly.Config.Protocol.Timeout` |
| `order` | int | `0`（未指定） | 启动次序，越小越先 | `app/boot/boot.go` 注册的 `app.Spec.Order` |
| `proto` | string | 同 stem 的 `.proto` | 协议文件（相对当前 TOML） | `app/pb/<group>/` |
| `codec` | string 或 table | `cmd16` | 线格式，见 §2 | `app/boot/<name>/codec.go` |

细节：

- **`name` 推导**：文件名去掉 `.toml`，`.` 和 `-` 换成 `_`。
  `device.server.toml` → `device_server`；必须能当 Go 标识符。
- **`listen` / `dial` 二选一**，同时写会直接报错；都不写则是纯契约文件。
  省略 scheme 时按 `tcp://` 处理。
- **`proto` 推导**：`echo.server.toml` 默认找 `echo.server.proto`。
  想共用一份协议时显式写 `proto = "echo.proto"`（`prism init` 就是这么生成的）。
- **`use` 的合并顺序**：先套 spec 的 `codec` 与 `[[route]]`，再用本文件的
  `codec` 覆盖；`proto` 以本文件为准。spec 里**禁止**出现 `use` / `listen` / `dial`。
- **`order` 决定启动顺序**：显式写就按数值升序（必须 ≥ 0）；不写则 server 先于
  client，同角色按服务名。app 会等 server 真正监听成功（`assembly.OnListen`）
  再拉起下一个服务，所以 client 不会先拨号告警、再靠重连兜底。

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

## 4b. `*.sql`：数据表模型

把 `CREATE TABLE` 放进**契约所在目录**，`prism gen` 会扫描并生成
`services/<name>/model/`（一表一文件）：

```go
row := &model.OtaTask{TaskId: "t1", TerminalId: 7}
_ = row.Create()
got, _ := (&model.OtaTask{TaskId: "t1"}).Get()      // 不存在返回 (nil, nil)
_ = got.Modify(map[string]any{"progress": 50})
_ = got.Remove()

list, total, _ := model.QueryOtaTask().
    Where(model.OtaTaskCol.TerminalId.Eq(7)).
    Find()
```

- 方法不传 `db`：直接用 `store.Store().DB()`（装配层 Init 一次）。
- 建表：`pkg/db.Migrate` 执行由 MySQL 结构转写的 SQLite DDL。
- 不引入 gorm，底层是 `pkg/db` 的轻量 `Query` 构造器。

## 5. `[[route]]`：一条路由 = 一个方法

| 键 | 类型 | 默认 | 作用 |
|---|---|---|---|
| `from` | string | 必填 | 谁发起：`client` / `server` |
| `req` | string | 必填 | 请求消息名（`.proto` 里必须存在） |
| `resp` | string | 空 | 应答消息名；省略即单向通知 |
| `req_cmd` | int | 由 codec 决定 | 请求命令号，如 `0x01` |
| `resp_cmd` | int | 由 codec 决定 | 应答命令号；**无 `resp` 时禁止写** |
| `bind` | string | 空 | 登录绑定的身份字段，**只能 `from = "client"`** |
| `bind_method` | string | `To` + 字段名 | 覆盖生成的身份方法名 |
| `public` | bool | `false` | 生成对外 API，其他服务经 `p.<Svc>` 调用；**只能标在接收端** |
| `kind` | string | 按方向推导 | 处理器形态：`handle` / `notify` / `once` / `periodic` |
| `interval` | duration | 空 | `kind = "periodic"` 的默认周期 |
| `interval_from` | string | 空 | 应答消息里可覆盖周期的字段名（秒） |

细节：

- **方法名固定**：`req` 去掉 `Req` 后缀（`CheckOTAReq` → `CheckOTA`），
  与报文严格 1:1，**不再有 `name` 键**。
- **`bind`**：收到该请求时，把消息里的这个字段当作连接身份注册进去。
  `bind = "device_mac"` → 生成 `ctx.ToDeviceMac()`；服务端用
  `ctx.Session.Send("dev-1", cmd, req, ans)` 定向推送。
- **`bind_method`**：只想改方法名、不改绑定字段时用，例如
  `bind = "devicemac"` + `bind_method = "ToDeviceMac"`。
- **`kind`**：决定生成哪种业务方法——

  | kind | 方向 | 生成的方法 | 驱动 |
  |---|---|---|---|
  | `handle` | 对端发起 + 有 `resp` | `(ctx, req) (*pb.Ans, error)` | 收到报文 |
  | `notify` | 对端发起 + 无 `resp` | `(ctx, req) error` | 收到报文 |
  | `once` | 本端发起 | `(ctx) error` | 连接建立后一次 |
  | `periodic` | 本端发起 | `(ctx) error` | 按 `Timer` 周期 |

  不写时按方向推导：接收端有 `resp` 即 `handle`，否则 `notify`；
  发起端不写则**不生成方法**（保持旧契约兼容）。

- **`interval` / `interval_from`**：仅 `periodic` 使用。`interval` 填进生成的
  `Timer()`；`interval_from` 指向应答消息里的字段，框架在每次应答后自动
  `SetTimer`，业务无需处理。

  ```toml
  [[route]]
  from          = "client"
  req           = "PingReq"
  resp          = "PingAns"
  kind          = "periodic"
  interval      = "4s"
  interval_from = "interval"   # PingAns.interval（秒）
  ```

- **旧写法 `[route.trigger]`** 仍然可用：`interval` 等价于
  `kind = "periodic"`，`login_after` 等价于 `kind = "once"`（登录延迟不再单独配置，
  一次性任务天然在登录成功后才跑）。写在接收端会直接报错。

## 6. 五种处理器形态 × 生成物

| 形态 | 触发条件（本端视角） | 业务方法 | 资源入口 |
|---|---|---|---|
| `handle` | `from` = 对端 + 有 `resp` | `(ctx, req) (*pb.Ans, error)` | `ctx.Cache` / `ctx.DB` / `ctx.Session` |
| `notify` | `from` = 对端 + 无 `resp` | `(ctx, req) error` | 同上 |
| `once` | `from` = 本端 + `kind = "once"` | `(ctx) error` | 同上 |
| `periodic` | `from` = 本端 + `kind = "periodic"` | `(ctx) error` + `Timer(task)` | 同上 |
| 本地任务 | `[[task]]` | `(ctx) error` + `Timer(task)` | 同上 |

所有业务方法的第一个参数都是标准 `context.Context`，依赖挂在 `Handler` 上：

```go
h.Session.Send(ctx, cmd, req, ans)         // 请求-应答
h.Session.SendNoReply(ctx, cmd, req)       // 单向
h.Session.Send(ctx, id, cmd, req, ans)     // 服务端定向（第一个参数是 clientID）
h.Cache / h.DB                             // 未启用对应契约时字段不存在
h.SetTimer(TaskPing, 10*time.Second)       // 运行期改周期，≤0 恢复 Timer 默认值
```

## 6b. `[fileproxy]`：文件代理（U 盘 / OSS / 本地缓存）

随服务启动一个 HTTP 服务，供本机 OTA 与**其他板子**拉取升级包：

| 键 | 默认 | 说明 |
|---|---|---|
| `enabled` | `false` | 是否随服务启动 |
| `addr` | `:8080` | 监听地址；`0.0.0.0:8080` 允许别的板子访问 |
| `self_addr` | 空 | 「本机访问自己」的地址；空则由 `addr` 推导（`0.0.0.0`/`:` 回落 `127.0.0.1`） |
| `oss` | 空 | 回源 OSS 基础地址 |
| `usb_dir` | 空 | U 盘挂载目录，如 `/mnt/usb/ota` |
| `cache_dir` | `/tools/repos` | 本地缓存目录 |
| `max_size_mb` | `4096` | 缓存上限 |
| `download_timeout` | `10m` | 单次回源超时 |
| `oss_sign` | 空 | `v1`（阿里云 OSS）/ `v4`（S3 兼容）；空表示不签名 |
| `oss_ak` / `oss_sk` | 空 | 必须成对；只存内存，不落盘、不打印 |
| `oss_region` | `us-east-1` | `v4` 用 |
| `oss_tls_ca` | 空 | 自建网关 CA（PEM 内容，直接写变量） |
| `oss_tls_cert` / `oss_tls_key` | 空 | 双向认证的客户端证书与私钥（PEM 内容） |

```toml
[fileproxy]
enabled          = true
addr             = "0.0.0.0:8080"
oss              = "https://bucket.oss-cn-hangzhou.aliyuncs.com"
usb_dir          = "/mnt/usb/ota"
cache_dir        = "/tools/repos"
oss_sign         = "v1"
oss_ak           = "LTAI..."
oss_sk           = "..."
oss_tls_ca       = """-----BEGIN CERTIFICATE-----..."""
oss_tls_cert     = """-----BEGIN CERTIFICATE-----..."""
oss_tls_key      = """-----BEGIN PRIVATE KEY-----..."""
```

对外路由：

```
GET /health         健康检查
GET /status         缓存命中率、体积、U 盘文件数
GET /api/usb        列出 U 盘可下载文件
GET /usb/<path>     U 盘直读
GET /oss/<path>     回源 OSS（带本地缓存与 singleflight 去重）
```

TLS 材料只从配置变量读取，**不落 certs 目录**；构造 Transport 后不再保留 PEM。

## 7. `[[task]]`：本地周期任务

不绑报文、只吃上下文的周期任务：

```toml
[[task]]
name     = "CleanCache"     # 生成 handler/clean_cache.go 与 TaskCleanCache 常量
interval = "10m"
```

任务名必须合法且不能与路由方法重名；`Timer()` 里的默认值同样来自这里。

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
| `kind = handle 需要 resp` | handle 路由没写应答 |
| `kind = notify 不能声明 resp` | notify 路由写了应答 |
| `kind = periodic 需要 interval` | 周期路由没写 interval |
| `kind = once 不能声明 interval` | 一次性路由写了 interval |
| `未知 kind` | kind 不是四种取值之一 |
| `trigger 永远不会触发` | 发送时机写在了接收端 |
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

[[route]]
from     = "client"
req      = "ReportReq"
resp     = "ReportAns"
req_cmd  = 0x02
resp_cmd = 0x82
public   = true                  # 生成 api.go，其他服务可经 p.DeviceServer.Report 调用

[[route]]
from     = "server"
req      = "PushNotify"          # 本端发起、不回
req_cmd  = 0x03
kind     = "periodic"
interval = "30s"                 # 每 30 秒推一次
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

[[route]]
from     = "client"
req      = "ReportReq"
resp     = "ReportAns"
req_cmd  = 0x02
resp_cmd = 0x82
kind     = "periodic"
interval = "10s"                 # 登录成功后每 10 秒一次
```

同一份 `.proto`，两端各写一份 TOML。**两端的命令号必须自己对齐**：框架按各自
TOML 生成各自的命令号表，不做跨服务交叉校验，写错了要到运行时才会暴露。
