# 用户指南

> 这份文档按「你要做什么」组织。想知道每个 TOML 键的完整含义，看 [USAGE.md](USAGE.md) 第 2 章。

## 一、五分钟跑通

```bash
# 1. 装工具（一次性）
go install github.com/lucas-sw/prism/cmd/prism@v0.1.0-opss.3
go install github.com/lucas-sw/prism/cmd/protoc-gen-prism@v0.1.0-opss.3

# 2. 建工程
mkdir mydemo && cd mydemo
prism init example.com/mydemo

# 3. 写三个文件（见下）
# 4. 生成
prism gen

# 5. 解析依赖并运行
go get github.com/lucas-sw/prism@v0.1.0-opss.3
go run .
```

## 二、你要写的只有三个文件

```text
configs/<group>/
├── <group>.proto          消息定义（含可选的 Packet 信封）
├── <group>.server.toml    server 端：port + 命令表
└── <group>.client.toml    client 端：port + target + 命令表
```

`<group>` 是你的 **service 名**，随便起（合法 Go 包名即可，如 `device`、`board`、`session`）。

### 最小示例

**`configs/device/device.proto`**

```proto
syntax = "proto3";
package device;
option go_package = "example.com/mydemo/protocol/device;devicepb";

message LoginReq { string client_id = 1; }
message LoginAns { bool ok = 1; }
message ReportReq { string device_id = 1; double temp_c = 2; }
message ReportAns { bool accepted = 1; }
```

**`configs/device/device.server.toml`**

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

[[command]]
group     = "device"
initiator = "client"
req_cmd   = 0x10
req_msg   = "ReportReq"
resp_cmd  = 0x90
resp_msg  = "ReportAns"
```

**`configs/device/device.client.toml`** — 与 server 相同，只多一行：

```toml
port   = 19400
target = "device-server"     # ← 指向 server 的 app 名
```

> `app` 名由文件名推导：`device.server.toml` → app `device-server`。

## 三、业务代码只改一个文件

`prism gen` 之后：

```text
apps/device-server/
├── app.go                装配壳
├── app_gen.go            机械装配（生成，别改）
├── api.go                对外接口（生成，别改）
├── envelope_gen.go       信封适配（生成，别改）
├── controller/device/    协议入口（生成，别改）
└── service/device/service.go   ★ 你只改这个
```

生成的骨架：

```go
func (s *Service) ReportReq(ctx context.Context, deviceId string, tempC float64) (*pb.ReportAns, error) {
    return nil, fmt.Errorf("ReportReq: %w", ErrNotImplemented)
}
```

你填空：

```go
func (s *Service) ReportReq(ctx context.Context, deviceId string, tempC float64) (*pb.ReportAns, error) {
    slog.Info("report", "device", deviceId, "temp", tempC)
    return &pb.ReportAns{Accepted: true}, nil
}
```

**参数从哪来？** 按 proto 消息的字段顺序，`ctx` 之后依次是各字段。
需要信封信息（命令号、终端地址）时用 `ctx`：

```go
if meta, ok := interaction.EnvelopeMetaFrom(ctx); ok {
    // meta.Cmd / meta.ReqID / meta.SrcTermID / meta.DstTermID / meta.Code
}
```

## 四、按场景选择配置

### 场景 A：普通 TCP 服务（默认）

什么都不用配。框架用内置外壳：2 字节大端长度 + 1 字节命令号。

```toml
port = 19400
[[command]]
...
```

### 场景 B：报文自带信封（业务头在 protobuf 里）

比如报文长这样：

```proto
message Packet {
  uint32 command = 1;
  uint32 request_id = 2;
  uint32 source_terminal_id = 3;
  bytes  payload = 4;
}
```

在 TOML 里声明一次：

```toml
[envelope]
message       = "Packet"        # 信封消息名
resp_cmd_mask = 0x80            # 应答命令号 = 请求 | 0x80

[envelope.fields]               # 信封里各字段实际叫什么
cmd         = "command"
req_id      = "request_id"
src_term_id = "source_terminal_id"
dst_term_id = "target_terminal_id"   # 有就写
code        = "code"                 # 有就写，没有可以省略
payload     = "payload"
```

**载荷形态**由 `payload_kind` 决定：

| 你的 proto | `payload_kind` |
| --- | --- |
| `bytes payload = 4;` | 不写（默认 `bytes`） |
| `SomeMsg body = 4;` | `message` |
| `oneof body { A a = 4; B b = 5; }` | `oneof` |
| 没有载荷字段，整条消息就是业务数据 | `none` |

**字段可以嵌套**（头再包一层）：

```toml
[envelope.fields]
cmd     = "header.command"
req_id  = "header.request_id"
payload = "body"
```

### 场景 C：报文有魔数 / CRC（非 protobuf 头）

```toml
[transport]
kind  = "udp"
magic = [0xFE]                        # 首部魔数
tail  = [0x52, 0x47, 0x4B, 0x41]      # 尾部 "RGKA"

[envelope]
endian = "be"
resp_cmd_mask = 0x80

[[envelope.binary_header]]
field = "cmd"
type  = "u16"

[[envelope.binary_header]]
field = "crc"
type  = "u16"
algorithm = "crc16-modbus"
covers    = "payload"
```

`field` 可选值：`magic` / `cmd` / `req_id` / `src_term_id` / `dst_term_id` / `code` / `length` / `crc` / `reserved`
`type` 可选值：`u8` / `u16` / `u32` / `u64` / `i32` / `bytes`（需 `size`）

### 场景 D：整帧就是一个 protobuf 消息

命令号在消息字段里，不在帧首字节：

```toml
[transport]
kind = "udp"
cmd_in_protobuf = true

[envelope]
message = "Packet"
# cursor 字段照常配置
```

## 五、常见组合速查

| 你的协议 | 配置 |
| --- | --- |
| 普通 TCP，命令号在帧首 | 不配 `[envelope]`、不配 `[transport]` |
| TCP + 长度前缀 + protobuf Packet | `[envelope]`，不配 `[transport]` |
| UDP + 魔数 + 尾标记 + protobuf Packet | `[envelope]` + `[transport]{kind=udp, magic, tail, cmd_in_protobuf}` |
| UDP/TCP + 二进制头 + CRC | `[[envelope.binary_header]]` |
| 双端（同进程跑 server + client） | 两份 TOML，client 加 `target` |

## 六、运行期要做的三件事

### 1. 主动断开会话（升级补报）

```go
rt.SetClientID(newTerminalID)   // 身份变了先更新
rt.Invalidate(ctx)              // 触发断开 → 重连 → 重新登录
```

回调时序：

| 事件 | `OnOffline` | `OnOnline` |
| --- | --- | --- |
| 首次断开 | ✅ | — |
| 重连成功 | — | ✅ |
| `Invalidate` 后断开 | ✅ | — |
| `Invalidate` 后重连成功 | — | ✅ |

### 2. 周期任务调间隔

```go
// 任务名 = 请求消息名
rt.Scheduler().SetInterval("HeartbeatReq", 30*time.Second)
```

任务必须在 `Start` 前注册；`SetInterval` 优先于 `periodic` 声明。

### 3. 内网依赖

```bash
prism proxy /path/to/prism-source    # prism 自身
go env -w GOPROXY=...                 # 第三方依赖
```

## 七、排错

| 现象 | 原因 |
| --- | --- |
| `[gen:envelope] ... 类型为 enum，期望 uint32` | 该字段语义需要整型，检查 `[envelope.fields]` 指向 |
| `[gen:transport] cmd_in_protobuf = true 但未配置 [envelope]` | 补上 `[envelope].message` |
| `[config:conflict] (type=server, port=X) 冲突` | 两个 server 用了同一端口 |
| `[config:cycle] depends 存在循环依赖` | `depends` 成环 |
| `group "x" not allowed`（旧版报错） | 升级 prism 到 v0.1.0-opss.3+ |
| 编译报 `undefined: XxxService` | `prism gen` 未跑或失败 |

## 八、想深入

| 主题 | 文档 |
| --- | --- |
| 每个 TOML 键的完整说明 | [USAGE.md](USAGE.md) 第 2 章 |
| 为什么这样分层 | [ARCHITECTURE.md](ARCHITECTURE.md) |
| 工程范式与目录约定 | [PARADIGM.md](PARADIGM.md) |
| 改了代码怎么验收 | [VERIFY.md](VERIFY.md) |
| 发版流程 | [RELEASE.md](RELEASE.md) |
