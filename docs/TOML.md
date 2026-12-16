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
| `name` | string | 由文件名推导 | 服务名，同时是 Go 包名 | `services/<name>/`、`internal/boot/<name>/` |
| `use` | string | 空 | 复用一份 `*.spec.toml`（**只支持 1 层**） | 合并进来的指标与路由 |
| `listen` | string | 空 | `tcp://host:port` / `udp://host:port`，本端监听 | `internal/boot/<name>/run.go` 的 Listen |
| `dial` | string | 空 | 同上，本端拨号 | `internal/boot/<name>/run.go` 的 Dial |
| `reconnect` | duration | `2s` | 客户端断线重拨间隔 | 重拨循环 |
| `lease` | duration | `0`（关闭） | 空闲租约：超过该时长没有收到任何入站帧就判定离线（`eof` / `lease`）。服务端：从注册表剔除并触发 OnOffline；客户端：自动重连并重新登录 | 断线回调 + 注册表移除 / 重连重登 |
| `timeout` | duration | `5s` | 发起请求的默认超时 | `assembly.Config.Protocol.Timeout` |
| `order` | int | `0`（未指定） | 启动次序，越小越先 | `internal/boot/z_boot.go` 注册的 `app.Spec.Order` |
| `proto` | string | 同 stem 的 `.proto` | 协议文件（相对当前 TOML） | `internal/pb/<group>/` |
| `codec` | string 或 table | `cmd16` | 线格式，见 §2 | `internal/boot/<name>/codec.go` |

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

## 2. `codec`：线格式

```toml
codec = "cmd16"          # 简写
```

```toml
[codec]
type = "custom"
file = "dcps.go"         # 自定义线格式实现（见 6c 节）
```

| `type` | 帧格式 | 命令号来源 | 额外键 |
|---|---|---|---|
| `cmd16` | `[2B len][1B cmd][proto]` | 帧首 1 字节 | 无 |
| `cmd32` | `[4B len][2B cmd][4B seq][proto]` | 帧首 2 字节，带流水号 | 无 |
| `custom` | 由业务 `wire.Codec` 决定 | 业务实现决定 | `file` |


- `cmd16` / `cmd32` **不接受任何 `[codec]` 额外键**，写了会报错。
- `cmd32` 的命令号上限是 2 字节（`0xFFFF`），超出报错。
- `custom` 不接受 `req_cmd` 之外的额外键；线格式由业务 `wire.Codec` 决定。
- 换线格式只改这一行，`prism gen` 会重算命令号表与配对表。

## 3. `[cache]`：服务级内存缓存

| 键 | 类型 | 默认 | 作用 |
|---|---|---|---|
| `enabled` | bool | `false` | 是否给本服务注入 `cache.Store` |
| `shards` | int | `32` | 分片数 |
| `ttl` | duration | `0`（不过期） | 默认过期时间 |
| `max_entries` | int | `0`（不限） | 单实例条目上限 |

只生成**装配**：`services/<name>/cache/cache.go` 里的 `Init` 与泛型 `Set/Get/GetOrSet`。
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
row := &db.OtaTask{TaskId: "t1", TerminalId: 7}
_ = row.Create()
got, _ := (&db.OtaTask{TaskId: "t1"}).Get()      // 不存在返回 (nil, nil)
_ = got.Modify(map[string]any{"progress": 50})
_ = got.Remove()

list, total, _ := model.QueryOtaTask().
    Where(db.OtaTaskCol.TerminalId.Eq(7)).
    Find()
```

- 方法不传 `db`：直接用 `DB()`（同包，装配层 Init 一次）。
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
| `bind` | string | 空 | 登录帧的身份字段（业务唯一），**只能 `from = "client"`** |
| `bind_method` | string | 空 | 身份的业务校验规则：`mac` / `uuid` / `sn` / `digits` / `ident` |
| `public` | bool | `false` | 生成对外 API，其他服务经 `app.<Svc>` 调用；**只能标在接收端** |
| `kind` | string | 按方向推导 | 处理器形态：`handle` / `notify` / `once` / `periodic` |
| `interval` | duration | 空 | `kind = "periodic"` 的默认周期 |
| `interval_from` | string | 空 | 应答消息里可覆盖周期的字段名（秒） |
| `interval_task` | string | 空 | `interval_from` 改的是哪个周期任务；登录帧下发心跳时用 |

细节：

- **方法名固定**：`req` 去掉 `Req` 后缀（`CheckOTAReq` → `CheckOTA`），
  与报文严格 1:1，**不再有 `name` 键**。
- **`bind`**：标记「哪一帧是登录帧」，同时选定一个**业务上唯一**的字段作为
  连接身份。服务端收到该帧后把身份登记进注册表，从此才具备定向发送能力：
  `h.Session.Send(ctx, "dev-1", ...)` / `h.Session.SendNoReply(ctx, "dev-1", ...)`；
  遍历在线设备用 `h.Session.OnlineClientIds()`，判在线用 `h.Session.IsClientOnline(id)`。

  bind 有两条硬性约定，违反会在 `prism gen` 阶段报错：

  1. **一个服务只能有一条 bind 路由**，且**必须有 `resp`**（登录必须回包，
     客户端才知道成败，也才有机会收到拒绝原因）；
  2. **客户端侧登录必须是 `once`**：连接建立后第一件事就是登录。
     漏写 `kind` 时按 `bind` 自动推导为 `once`，并永远排在其它一次性任务之前。

  服务端声明 bind 后自动开启「登录前只放行登录帧」：未登记身份的连接发来业务帧
  会被拒绝并断开，避免在 `ClientID` 为空的半就绪连接上执行业务。

  **定向发送的参数类型跟随 bind 字段**（不需要自己转字符串）：

  | 契约 | 生成的方法 |
  |---|---|
  | `bind = "terminal_id"`（int32） | `Send(ctx, []int32{1,2,3}, cmd, req, ans)` |
  | `bind = "device_mac"`（string） | `Send(ctx, []string{"a","b"}, cmd, req, ans)` |
  | 未声明 bind | `Send(ctx, clientID string, cmd, req, ans)`（原样） |

  多目标是**逐台串行**发送（`resp` 是同一个消息实例，并发写会互相覆盖）；
  单台离线不影响其余设备，失败项用 `errors.Join` 聚合返回。
  单台发送就是单元素切片；群发用 `h.Session.OnlineClientIds()`（已是 bind 类型）。

  身份缺失或非法（空、含不可打印字符、超长、被别的活跃连接占用、不符合 `bind_method`
  规则）一律**登录失败**：服务端回包说明原因（`LoginAns` 里声明了 `ok` / `reason`
  就自动填），随后关闭连接。客户端只会看到明确的拒绝原因，而不是「连接莫名消失」。

  客户端侧同样闭环：登录应答声明了 bool 字段时，`Send` 会把它当失败标记——
  `ok = false` 直接返回 `登录被拒: <reason>`，`runOnce` 失败并进入重连，
  绝不会在服务端没登记的情况下继续跑周期任务。

- **`bind_method`**：身份的业务校验规则，在框架内置校验（非空 / 可打印 / ≤128 字节）
  之上追加格式约束。可选 `mac` / `uuid` / `sn` / `digits` / `ident`，写错会在
  `prism gen` 阶段报错并列出全部可选值。
- **`kind`**：决定生成哪种业务方法——

  | kind | 方向 | 生成的方法 | 驱动 |
  |---|---|---|---|
  | `handle` | 对端发起 + 有 `resp` | `(ctx, req) (*pb.Ans, error)` | 收到报文 |
  | `notify` | 对端发起 + 无 `resp` | `(ctx, req) error` | 收到报文 |
  | `once` | 本端发起 | `(ctx) error` | 连接建立后一次 |
  | `periodic` | 本端发起 | `(ctx) error` | 按 `Timer` 周期 |
  | `emit` | 本端发起 | `(ctx, req) (*pb.Ans, error)` | **业务自己调**，框架不调度 |

  四种驱动方式一览：

  | 驱动 | 由谁触发 | 典型用途 |
  |---|---|---|
  | 连接建立 | 框架，`once`，登录永远排第一 | 登录、握手 |
  | 周期定时 | 框架调度器，**登录成功后**才开始计时 | 心跳、状态上报 |
  | 收到报文 | 对端发来即执行（`handle` 收+回 / `notify` 只收） | 命令处理；处理中可再向别的设备发 |
  | 业务按需 | 业务代码主动调用（`emit`） | OTA 进度推送、事件通知 |

- **周期可以运行期改**，三个入口：
  1. `h.SetTimer(TaskX, d)`：业务随时改任意周期任务（含 `[[task]]`）；
  2. `interval_from`（`periodic` 路由）：应答里改**自己**的周期；
  3. `interval_from` + `interval_task`（`once` 登录路由）：登录应答里给
     **另一个**周期任务下发周期——服务端决定心跳多快，客户端不必写死：

     ```toml
     [[route]]
     from          = "client"
     req           = "LoginReq"
     resp          = "LoginAns"
     req_cmd       = 0x01
     resp_cmd      = 0x81
     bind          = "device_mac"
     interval_from = "heartbeat_sec"   # LoginAns 里的整数字段（秒）
     interval_task = "Heartbeat"       # 要改的周期任务；只有一个周期任务时可省略
     ```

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

所有业务方法的第一个参数都是标准 `context.Context`；会话能力在 `h.Session` 上，
缓存走 `cache.Set/Get`，数据库走 `db.DB()`（每个工具一个包）：

```go
h.Session.Send(ctx, cmd, req, ans)         // 请求-应答
h.Session.SendNoReply(ctx, cmd, req)       // 单向
h.Session.Send(ctx, id, cmd, req, ans)     // 服务端定向（第一个参数是 clientID）
cache.Set/Get                      // 缓存；未启用 [cache] 时编译不过
db.DB()                            // 数据库；未配置 DSN 时返回 nil
h.SetTimer(TaskPing, 10*time.Second)       // 运行期改周期，≤0 恢复 Timer 默认值
```

## 6b. `[httpproxy]`：边缘文件代理（OSS / URL / 本地目录）

随服务启动一个 HTTP 文件代理：

| 键 | 默认 | 说明 |
|---|---|---|
| `enabled` | `false` | 是否随服务启动 |
| `listen_addr` | `:8080` | 本机监听的 IP 和端口 |
| `download_base_url` | 空 | 设备可访问的代理基础 URL，例如 `http://192.168.1.10:7001` |
| `oss_origins` | 空 | OSS 源站列表，单个源站也可以写成数组 |
| `ca_dir` | 空 | HTTPS 回源时追加信任的 PEM 证书目录 |
| `cache_dir` | `/tools/repos` | 代理启动时自动创建的本地缓存目录 |
| `max_size_mb` | `4096` | 关闭代理时清理已完成缓存的目标上限，单位 MiB。非正值使用默认值 |
| `oss_ak` / `oss_sk` | 空 | 阿里云 OSS V1 签名；必须成对 |
| `usb_dir` | 空 | 本地目录 / U 盘挂载点 |

配置 `usb_dir` 时优先读取本地文件。使用 `oss_origins` 时，配置成对的 `oss_ak` 和 `oss_sk` 会启用 OSS 签名，否则直接通过 HTTP 或 HTTPS 回源。

```toml
[httpproxy]
enabled           = true
listen_addr       = "0.0.0.0:8080"
download_base_url = "http://192.168.1.10:8080"
oss_origins       = ["https://bucket.oss-cn-hangzhou.aliyuncs.com"]
cache_dir         = "/appops/dcps/pkg"
max_size_mb       = 2048
ca_dir            = "/appops/dcps/ssl"   # 可选，读取目录下的 *.pem

# 或者本地目录 / U 盘
# usb_dir         = "/mnt/usb/ota"
```

`oss_origins = ["https://a.example.com", "https://b.example.com"]` 会按域名首段区分源站。例如 `/f/a/ota.bin` 从 `https://a.example.com/ota.bin` 下载。也可以用 `"a=https://bucket.example.com"` 明确指定前缀。单个未指定前缀的源站保留完整对象路径。详见[多源站示例](../pkg/httpproxy/README.md)。

旧键 `addr`、`self_addr`、`oss` 分别对应 `listen_addr`、`download_base_url`、`oss_origins`。旧版字符串和数组都能读取。同一项同时写新旧键会报错。修改 TOML 后要用支持新键的 Prism 重新生成并编译。

使用 `ca_dir` 时，`url` 和 `oss` 驱动每次 HTTPS 回源都会重新读取该目录下的普通 `.pem` 文件，将证书追加到系统信任根。目录不存在或没有 PEM 时沿用系统信任根。目录不可读、文件不可读或某个 PEM 不含有效证书会导致本次回源失败。替换同一目录里的证书无需重新生成或重启。

### 设备下载路由

```text
GET /f/<key>        下载；支持 Range / HEAD / ETag
```

`cmd/httpproxy` 额外提供：

```text
GET /proxy?url=     网页/文件下载代理（默认拒绝内网地址）
GET /files          只读文件列表
GET /api/files      文件列表 JSON
POST /api/upload    上传（UploadDir + UploadToken）
GET /status         运行统计
```

### 在业务下发前选择下载地址

`prism gen` 会生成 `services/<svc>/httpproxy` 包并装配代理。运行时若监听端口占用或缓存目录创建失败，生成的启动代码会记录错误，主服务仍可启动。

收到完整的源站 URL 时，使用目标设备的连接 `peer`。以下示例使用上面的单源配置。

```go
rawURL := "https://bucket.oss-cn-hangzhou.aliyuncs.com/fw/app.tar.zst"
downloadURL := httpproxy.Proxy().ProxyURL(rawURL, peer.LocalAddr())
// http://192.168.1.10:8080/f/fw/app.tar.zst
```

- `ProxyURL` 优先采用 `download_base_url`。省略时使用监听主机和端口。监听 `0.0.0.0:8080` 等通配地址时，使用设备连接的本机 IP 和代理端口。部署在 NAT 或反向代理后面时，建议显式配置设备可访问的地址。
- 代理未启动、源站不匹配、URL 带查询参数或无法确定代理地址时，`ProxyURL` 原样返回输入。下发原始 OSS URL 时设备会直接请求 OSS，代理缓存和 `ca_dir` 均不参与。
- 已有对象路径时可调用 `httpproxy.URL("fw/app.tar.zst")`。它使用代理启动时的基础地址。未设置 `download_base_url` 且监听 `0.0.0.0:8080` 时，这个方法会使用 `http://127.0.0.1:8080`。

设备请求代理地址后才会触发下载。可使用以下命令下载、续传或查询响应头。

```bash
curl -O http://192.168.1.10:8080/f/fw/app.tar.zst
curl -C - -O http://192.168.1.10:8080/f/fw/app.tar.zst
curl -I http://192.168.1.10:8080/f/fw/app.tar.zst
```

完整的 `.tar.zst` 文件发布到 `cache_dir/<哈希>.tar.zst`，普通对象、断点及元数据在 `cache_dir/objects/`。根目录和 `objects/` 需位于同一个支持硬链接的文件系统。详见[缓存布局及清理](../pkg/httpproxy/README.md#缓存布局及清理)。

旧字段 `oss_sign`、`oss_region`、`max_concurrent`、`download_timeout`、`oss_tls_*` 已移除。

## 6c. `[codec] type = "custom"`：自定义帧格式

协议自带帧头（魔数、长度字段、CRC、加密标志）时用 `custom`：
分帧、头部解析、校验与加解密全部交给业务文件，prism 只负责注入。

```toml
[codec]
type = "custom"
file = "dcps.go"        # 相对契约目录；首次生成会铺一份可编译的骨架
```

业务文件实现两个函数：

```go
// 一帧的起止：协议自带长度字段，不能用框架的长度前缀
func FrameWirer() pnet.Wirer

// 头部解析：返回命令号、关联号、载荷；每个连接调用一次
func FrameCodec(p *session.Peer) session.WireCodec
```

生成的 `internal/boot/<svc>/z_frame.go` 只做转发；`run.go` 把它装进
`Blueprint.Wirer` 与 `Blueprint.WireCodec`，并把 Framer 固定为
`WholeBodyFramer`（帧边界已由 Wirer 决定）。

要点：

- **帧边界归业务**：`Split` 必须按协议自己的长度字段读完整帧，`Wrap` 原样写出。
  用框架默认的长度前缀会和真实对端对不上。
- **`CarriesSeq` 返回 false** 表示帧里没有关联号，框架按「同一命令单在途」配对，
  与 `cmd16` 一致；协议带序号时返回 true 并在 `Decode/Encode` 里读写它。
- **每连接一次** `FrameCodec(p)`：需要按对端区分密钥或状态时，用
  `p.ClientID()` 或 `p.Conn().RemoteAddr()` 绑定。
- 首次生成铺的骨架是「魔数 0x2323 + len(2) + cmd(1) + payload + crc32(4)」
  布局（即 DCPS 帧），换成别的协议只改骨架里的几个函数即可；骨架归业务，
  `prism gen` 不会覆盖。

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
| `未知编解码器` | `codec` 不是 cmd16 / cmd32 / custom |
| `超出 2 字节上限` | `cmd32` 下命令号 > `0xFFFF` |
| `缺少 file` | `custom` 没给实现文件 |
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
bind     = "device_mac"          # 登录帧；服务端据此按身份定向发送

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
