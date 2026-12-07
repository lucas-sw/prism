# TOML 关键字教程

> Prism 有两类 TOML，职责完全不同，**混用是最常见的错误来源**。
>
> | 文件 | 位置 | 谁读 | 作用 |
> | --- | --- | --- | --- |
> | **契约** `<group>.server.toml` / `<group>.client.toml` | `configs/<group>/` | `prism gen` | 生成代码 |
> | **运行期配置** `prism.toml` | 工程根 | 程序运行 | 运行参数 |

本文按「契约 → 运行期」顺序，逐个关键字说明。

---

# 第一部分：契约 TOML

位置：`configs/<group>/<group>.{server,client}.toml`

**这是你唯一需要手写的配置**。改完执行 `prism gen`。

## 1. 顶层键

```toml
proto     = "device.proto"      # 可选：默认取同名 .proto
app       = "gateway"           # 可选：默认由文件名推导（device.server → device-server）
type      = "server"            # 可选：默认由文件名推导
port      = 19400               # 可选
target    = "device-server"     # client 必填
depends   = ["core"]            # 可选，拓扑依赖
```

| 键 | 必填 | 默认 | 说明 |
| --- | --- | --- | --- |
| `proto` | 否 | `<group>.proto` | 协议文件，路径相对本 TOML 所在目录 |
| `app` | 否 | `<group>-<type>` | 输出目录名 `apps/<app>/` |
| `type` | 否 | 由文件名 `.server.` / `.client.` 推导 | `server` 或 `client` |
| `port` | 否 | —— | 端口。server 用于 listen，client 用于 dial |
| `target` | **client 必填** | —— | 连接的 server app 名 |
| `depends` | 否 | —— | 依赖的其他 app 名，影响启动顺序 |

> **文件名即意图**：`device.server.toml` 自动推导出 `app = "device-server"`、`type = "server"`、`proto = "device.proto"`。三个键都可以不写。

## 2. `[[command]]` —— 命令表

每条命令一段。**这是契约的核心**。

```toml
[[command]]
group      = "device"          # 必填：命令分组 = 你的 service 名
initiator  = "client"          # 必填：谁发起 client|server
req_cmd    = 0x01              # 必填：请求命令号 0x00-0xFF
req_msg    = "LoginReq"        # 必填：请求消息名
resp_cmd   = 0x81              # 有应答时必填
resp_msg   = "LoginAns"        # 有应答时必填
bind_field = "client_id"       # 可选：登录命令的身份字段
```

| 键 | 必填 | 取值 | 说明 |
| --- | --- | --- | --- |
| `group` | ✅ | 合法 Go 包名 | 命令分组，决定 `controller/<group>/` 与 `service/<group>/` |
| `initiator` | ✅ | `client` / `server` | 谁发起这条命令 |
| `req_cmd` | ✅ | `0x00`–`0xFF` | 请求命令号 |
| `req_msg` | ✅ | proto 消息名 | 请求消息 |
| `resp_cmd` | 条件 | `0x00`–`0xFF` | 有应答时必填 |
| `resp_msg` | 条件 | proto 消息名 | 有应答时必填 |
| `no_reply` | 否 | `true` | 单向命令，不要应答 |
| `bind_field` | 否 | req 的 string 字段名 | 登录命令用：该字段值作为身份 |
| `seq_field` | 否 | req 的整型字段名 | 并发配对用：该字段值作为流水号 |
| `periodic` | 否 | Go duration | 周期任务，如 `"30s"` |

### 示例：登录 + 上报

```toml
# 登录：带 bind_field，建立身份绑定
[[command]]
group      = "device"
initiator  = "client"
req_cmd    = 0x01
req_msg    = "LoginReq"
resp_cmd   = 0x81
resp_msg   = "LoginAns"
bind_field = "client_id"

# 上报：普通请求应答
[[command]]
group     = "device"
initiator = "client"
req_cmd   = 0x10
req_msg   = "ReportReq"
resp_cmd  = 0x90
resp_msg  = "ReportAns"

# 心跳：单向
[[command]]
group     = "device"
initiator = "client"
req_cmd   = 0x12
req_msg   = "HeartbeatReq"
no_reply  = true

# 周期任务
[[command]]
group     = "device"
initiator = "client"
req_cmd   = 0x51
req_msg   = "VersionPushReq"
resp_cmd  = 0xD1
resp_msg  = "VersionPushRes"
periodic  = "30s"
```

### 命令号规则

| 规则 | 说明 |
| --- | --- |
| 范围 | 必须 ≤ `0xFF`（`cmd16` 分帧只有 1 字节） |
| 唯一性 | 同一协议内不得重复 |
| 消息独占 | 同一条消息不得出现在两条命令中 |
| 应答方向 | 应答的 `initiator` 必须与请求相反 |

## 3. `[envelope]` —— 自定义信封

默认不需要。**当报文外层还有一层「头」**（如业务协议自带的 Packet）时配置。

```toml
[envelope]
message       = "Packet"        # 必填：信封消息名
resp_cmd_mask = 0x80            # 可选：应答命令号 = 请求 | 0x80
payload_kind  = "bytes"         # 可选：载荷形态
endian        = "be"            # 仅二进制头模式：be|le
```

| 键 | 必填 | 默认 | 说明 |
| --- | --- | --- | --- |
| `message` | ✅ | —— | proto 中的信封消息名 |
| `resp_cmd_mask` | 否 | `0` | 应答命令号掩码 |
| `payload_kind` | 否 | `bytes` | 见下表 |
| `endian` | 否 | `be` | 仅 `[[envelope.binary_header]]` 使用 |

### `payload_kind` —— 载荷在哪

| 取值 | 你的 proto 长这样 | 框架如何取载荷 |
| --- | --- | --- |
| `bytes`（默认） | `bytes payload = 6;` | 取该字段字节，业务层再解 |
| `message` | `SomeMsg body = 6;` | 直接交付该消息 |
| `oneof` | `oneof body { A a = 6; B b = 7; }` | 按命中分支交付 |
| `none` | 没有载荷字段，整条就是业务消息 | 整条消息即载荷 |

### `[envelope.fields]` —— 字段名映射

信封里各字段**实际叫什么**。

```toml
[envelope.fields]
cmd         = "cmd"                     # 必填
req_id      = "request_id"              # 必填
src_term_id = "source_terminal_id"      # 可选
dst_term_id = "target_terminal_id"      # 可选
code        = "code"                    # 可选
payload     = "payload"                 # payload_kind=none 时不写
```

| 键 | 必填 | 语义 | 可接受类型 |
| --- | --- | --- | --- |
| `cmd` | ✅ | 命令号 | 整型或 **enum** |
| `req_id` | ✅ | 关联号 | 整型或 **string** |
| `src_term_id` | 否 | 源终端 | `uint32` |
| `dst_term_id` | 否 | 目标终端 | `uint32` |
| `code` | 否 | 状态码 | `int32` |
| `payload` | 条件 | 载荷 | 按 `payload_kind` |

**支持点分路径**（头里再包一层）：

```toml
[envelope.fields]
cmd     = "header.command"
req_id  = "header.request_id"
payload = "body"
```

### `[[envelope.binary_header]]` —— 非 protobuf 二进制头

当报文头是**魔数 + 定长字段 + CRC**，不是 protobuf 消息时使用。

```toml
[[envelope.binary_header]]
field     = "magic"           # 逻辑含义
type      = "u16"             # 宽度
value     = 0xBEEF            # magic/reserved 用

[[envelope.binary_header]]
field = "cmd"
type  = "u32"

[[envelope.binary_header]]
field     = "crc"
type      = "u16"
algorithm = "crc16-modbus"
covers    = "payload"
```

| `field` 取值 | 必填 | 说明 |
| --- | --- | --- |
| `magic` | 否 | 魔数，解码时校验 |
| `cmd` | **必需** | 命令号 |
| `req_id` | 否 | 关联号 |
| `is_resp` | 否 | 应答标志 |
| `src_term_id` / `dst_term_id` | 否 | 终端 ID |
| `code` | 否 | 状态码 |
| `length` | 否 | 载荷长度（编码时自动填） |
| `crc` | 否 | 校验和 |
| `reserved` | 否 | 填充，可重复 |

| `type` | 宽度 |
| --- | --- |
| `u8` / `u16` / `u32` / `u64` | 1 / 2 / 4 / 8 |
| `i32` | 4（有符号） |
| `bytes` | 由 `size` 指定 |

| `algorithm` | 要求 `type` |
| --- | --- |
| `crc16-modbus`（默认） / `crc16-ccitt` | `u16` |
| `crc32-ieee` | `u32` |
| `sum8` | `u8` |

`covers`：`full`（默认，含头）或 `payload`（只算载荷）。

> 二进制头与 `[envelope].message` **互斥**，同时写会报错。

## 4. `[transport]` —— 传输外壳

默认是 TCP + 2 字节大端长度前缀 + 命令号在帧首。当协议自带外壳时配置。

```toml
[transport]
kind            = "udp"                       # tcp（默认）| udp
magic           = [0xFE]                      # 首部固定字节
tail            = [0x52, 0x47, 0x4B, 0x41]    # 尾部 "RGKA"
strip           = false                       # 交付前是否剥掉首尾
cmd_in_protobuf = true                        # 命令号在 protobuf 字段里
```

| 键 | 默认 | 说明 |
| --- | --- | --- |
| `kind` | `tcp` | `udp` 表示一报文一帧 |
| `magic` | 无 | 首部魔数，不匹配丢弃 |
| `tail` | 无 | 尾部标记，不匹配丢弃 |
| `strip` | `false` | `true` 时剥掉首尾再交付 |
| `cmd_in_protobuf` | `false` | 整帧即消息，命令号由 `[envelope]` 解析 |

> `cmd_in_protobuf = true` 时**必须同时配置 `[envelope]`**。

## 5. `[cache]` / `[db]` / `[[group]]`

```toml
[cache]
enabled = true         # 生成 cache 层并注入 handler

[db]
enabled = true         # 生成 db 层
ddl_dir = "ddl"        # ddl 目录

[[group]]
name = "device"        # 显式声明分组（不写则从 proto 文件名推导）
```

---

# 第二部分：运行期配置 `prism.toml`

位置：工程根。**由 `prism gen` 按需创建，`prism init` 不生成。**

## `[log]`

```toml
[log]
level = "info"      # debug | info | warn | error
```

## `[services.<name>]`

每个服务一节，`<name>` 是 app 名（如 `device-server`）。

```toml
[services.device-server]
listen     = "127.0.0.1:19400"   # server：监听地址
timeout    = 5                   # 请求超时（秒）
cache      = "10m"               # 缓存 TTL
cache_max  = 10000               # 缓存条目上限
cache_shards = 32                # 缓存分片数

[services.device-client]
dial      = "127.0.0.1:19400"    # client：对端地址
client_id = "device-client-001"  # client 必填：本端身份
reconnect = "1s"                 # 断线重拨间隔，"0" 关闭
timeout   = 5
```

| 键 | 适用 | 说明 |
| --- | --- | --- |
| `listen` | server | 监听地址 |
| `dial` | client | 对端地址 |
| `client_id` | client **必填** | 本端身份 |
| `reconnect` | client | 重拨间隔，`"0"` 关闭 |
| `timeout` | 两者 | 请求超时（秒） |
| `cache` / `cache_max` / `cache_shards` | 两者 | 缓存参数 |

## `[db]` / `[cache]` / `[protocol]`

```toml
[db]
enabled        = true
dsn            = "data/app.db"
ddl_dir        = "ddl"
log_sql        = false
slow_threshold = "200ms"
max_read_conns = 0
busy_timeout   = "5s"

[cache]
enabled     = true
shards      = 32
default_ttl = "5m"
max_entries = 10000

[protocol]
framing = "cmd16"
timeout = 5
```

---

# 第三部分：两类 TOML 的边界

| 问题 | 契约 TOML | 运行期 `prism.toml` |
| --- | --- | --- |
| 改端口 | ✅ `port` | ✅ `listen`/`dial` |
| 改命令号 | ✅ `req_cmd` | ❌ |
| 改日志级别 | ❌ | ✅ `[log].level` |
| 改缓存大小 | ❌ | ✅ `cache_max` |
| 加命令 | ✅ `[[command]]` | ❌ |
| 改 client_id | ❌ | ✅ `client_id` |

**判断方法**：

- 会**改变生成的代码** → 契约
- 只在**运行时生效** → `prism.toml`

## 操作顺序

```bash
# 改契约之后
prism gen          # 重新生成
go build ./...

# 只改 prism.toml
go build ./...     # 不需要 prism gen
```

---

# 第四部分：完整可运行示例

## 最小 TCP 服务

```text
configs/device/
├── device.proto
└── device.server.toml
```

**device.proto**

```proto
syntax = "proto3";
package device;
option go_package = "example.com/demo/protocol/device;devicepb";

message LoginReq { string client_id = 1; }
message LoginAns { bool ok = 1; }
```

**device.server.toml**

```toml
port = 19400

[[command]]
group      = "device"
initiator  = "client"
req_cmd    = 0x01
req_msg    = "LoginReq"
resp_cmd   = 0x81
resp_msg   = "LoginAns"
bind_field = "client_id"
```

## 带 protobuf 信封的 UDP 服务

```toml
[transport]
kind            = "udp"
magic           = [0xFE]
tail            = [0x52, 0x47, 0x4B, 0x41]
cmd_in_protobuf = true

[envelope]
message       = "Packet"
resp_cmd_mask = 0x80

[envelope.fields]
cmd         = "command"
req_id      = "requestId"
src_term_id = "sourceTerminalId"
dst_term_id = "destinationTerminalId"
payload     = "payload"

[[command]]
group      = "device"
initiator  = "client"
req_cmd    = 0x11
req_msg    = "LoginReq"
resp_cmd   = 0x91
resp_msg   = "LoginRes"
bind_field = "client_id"
```

## 校验你的配置

```bash
prism config check          # 校验 configs/ 下全部契约
prism config check -dir x   # 指定目录
```

---

# 附：常见报错

| 报错 | 原因 | 修复 |
| --- | --- | --- |
| `存在未知键: xxx` | 键名拼错或放错段 | 对照本文检查 |
| `未填写全部固定字段` | `[envelope.fields]` 缺 `cmd`/`req_id` 等 | 补上 |
| `payload_kind = "x" 无效` | 只支持 4 种 | `bytes`/`message`/`oneof`/`none` |
| `在 proto 中找不到信封消息` | `message` 名字不符 | 检查大小写 |
| `消息 Packet 中不存在字段` | `[envelope.fields]` 字段名错 | 对照 proto |
| `类型为 enum，期望 uint32` | 旧版本报错 | 升级到 v0.1.1+ |
| `cmd_in_protobuf = true 但未配置 [envelope]` | 缺信封 | 补 `[envelope].message` |
| `(type=server, port=X) 冲突` | 两个 server 同端口 | 换端口 |
| `client 必须声明 target` | client 缺 `target` | 指向 server 的 app 名 |
| `target "x" 未在任何契约中声明` | `target` 指向不存在的 app | 检查 server 契约的 app 名 |
| `depends 存在循环依赖` | 依赖成环 | 去掉一条 |
