# 示范模板

> 可直接复制到 `configs/<group>/` 使用。每个模板都经过实际 `prism init` → `prism gen` → `go build` 验证。

## 目录

1. [最小可用（TCP 单服务）](#1-最小可用tcp-单服务)
2. [带 protobuf 信封（双端）](#2-带-protobuf-信封双端)
3. [UDP + 魔数尾标记（DCPS 风格）](#3-udp--魔数尾标记dcps-风格)
4. [二进制头 + CRC](#4-二进制头--crc)
5. [含周期任务与缓存](#5-含周期任务与缓存)
6. [多协议多服务](#6-多协议多服务)

---

## 1. 最小可用（TCP 单服务）

**适用**：快速验证、内部工具、不需要额外外壳。

### `configs/demo/demo.proto`

```proto
syntax = "proto3";
package demo;
option go_package = "example.com/demo/protocol/demo;demopb";

message LoginReq { string client_id = 1; }
message LoginAns { bool ok = 1; }
```

### `configs/demo/demo.server.toml`

```toml
port = 19400

[[command]]
group      = "demo"
initiator  = "client"
req_cmd    = 0x01
req_msg    = "LoginReq"
resp_cmd   = 0x81
resp_msg   = "LoginAns"
bind_field = "client_id"
```

### 使用

```bash
prism init -module example.com/demo
prism gen
go mod tidy && go build ./...
```

---

## 2. 带 protobuf 信封（双端）

**适用**：报文外层有一层业务头（如 `Packet`），server 与 client 同进程跑。

### `configs/board/board.proto`

```proto
syntax = "proto3";
package board;
option go_package = "example.com/demo/protocol/board;boardpb";

// 信封：外层报文头
message Packet {
  uint32 cmd = 1;
  uint32 request_id = 2;
  uint32 src_terminal_id = 3;
  uint32 dst_terminal_id = 4;
  int32  code = 5;
  bytes  payload = 6;
}

message LoginReq   { string client_id = 1; }
message LoginAns   { bool ok = 1; }
message ReportReq  { string device_id = 1; double temp_c = 2; }
message ReportAns  { bool accepted = 1; }
```

### `configs/board/board.server.toml`

```toml
port = 19400

[envelope]
message       = "Packet"
resp_cmd_mask = 0x80

[envelope.fields]
cmd         = "cmd"
req_id      = "request_id"
src_term_id = "src_terminal_id"
dst_term_id = "dst_terminal_id"
code        = "code"
payload     = "payload"

[[command]]
group      = "board"
initiator  = "client"
req_cmd    = 0x01
req_msg    = "LoginReq"
resp_cmd   = 0x81
resp_msg   = "LoginAns"
bind_field = "client_id"

[[command]]
group     = "board"
initiator = "client"
req_cmd   = 0x10
req_msg   = "ReportReq"
resp_cmd  = 0x90
resp_msg  = "ReportAns"
```

### `configs/board/board.client.toml`

与 server 完全相同，**只多一行 `target`**：

```toml
port   = 19400
target = "board-server"      # ← 指向 server 的 app 名

# [envelope] 与 [[command]] 部分与 server 完全一致
```

> app 名由文件名推导：`board.server.toml` → `board-server`。

---

## 3. UDP + 魔数尾标记（DCPS 风格）

**适用**：报文带固定首尾标记，命令号在 protobuf 字段里。

### `configs/dcps/dcps.proto`

```proto
syntax = "proto3";
package dcps;
option go_package = "example.com/demo/protocol/dcps;dcpspb";

enum Command {
  CMD_UNSPECIFIED   = 0;
  CMD_LOGIN_REQ     = 0x11;
  CMD_LOGIN_RES     = 0x91;
  CMD_HEARTBEAT_REQ = 0x12;
  CMD_HEARTBEAT_RES = 0x92;
}

message Packet {
  uint32  protocol_version       = 1;
  Command command                = 2;   // enum 也支持
  string  request_id             = 3;   // string 关联号也支持
  uint32  source_terminal_id     = 4;
  uint32  destination_terminal_id = 5;
  bytes   payload                = 6;
}

message LoginReq     { string service_name = 1; }
message LoginRes     { bool accepted = 1; }
message HeartbeatReq { uint64 sequence = 1; }
message HeartbeatRes { uint64 sequence = 1; }
```

### `configs/dcps/dcps.client.toml`

```toml
port   = 19700
target = "dcps-server"

[transport]
kind            = "udp"
magic           = [0xFE]                      # 首部魔数
tail            = [0x52, 0x47, 0x4B, 0x41]    # 尾部 "RGKA"
cmd_in_protobuf = true                        # 命令号在 Packet.command

[envelope]
message       = "Packet"
payload_kind  = "bytes"
resp_cmd_mask = 0x80

[envelope.fields]
cmd         = "command"
req_id      = "request_id"
src_term_id = "source_terminal_id"
dst_term_id = "destination_terminal_id"
payload     = "payload"

[[command]]
group      = "session"
initiator  = "client"
req_cmd    = 0x11
req_msg    = "LoginReq"
resp_cmd   = 0x91
resp_msg   = "LoginRes"
bind_field = "service_name"

[[command]]
group     = "session"
initiator = "client"
req_cmd   = 0x12
req_msg   = "HeartbeatReq"
resp_cmd  = 0x92
resp_msg  = "HeartbeatRes"
```

> 因为 `cmd_in_protobuf = true`，必须配 `[envelope]`，否则生成期报错。

---

## 4. 二进制头 + CRC

**适用**：报文头不是 protobuf，而是魔数 + 定长字段 + 校验和。

### `configs/frame/frame.proto`

```proto
syntax = "proto3";
package frame;
option go_package = "example.com/demo/protocol/frame;framepb";

message LoginReq { string client_id = 1; }
message LoginAns { bool ok = 1; }
```

### `configs/frame/frame.server.toml`

```toml
port = 19800

[envelope]
endian        = "be"
resp_cmd_mask = 0x80

[[envelope.binary_header]]
field = "magic"
type  = "u16"
value = 0xBEEF

[[envelope.binary_header]]
field = "cmd"
type  = "u16"

[[envelope.binary_header]]
field = "req_id"
type  = "u32"

[[envelope.binary_header]]
field = "crc"
type  = "u16"
algorithm = "crc16-modbus"
covers    = "payload"

[[command]]
group      = "frame"
initiator  = "client"
req_cmd    = 0x01
req_msg    = "LoginReq"
resp_cmd   = 0x81
resp_msg   = "LoginAns"
bind_field = "client_id"
```

**可选算法**：`crc16-modbus`（默认）、`crc16-ccitt`、`crc32-ieee`、`sum8`

**生成的头**：22 字节 = magic(2) + cmd(2) + req_id(4) + reserved(0) + crc(2)

---

## 5. 含周期任务与缓存

**适用**：需要定时上报、结果缓存。

```toml
port = 19400

[envelope]
message = "Packet"
resp_cmd_mask = 0x80

[envelope.fields]
cmd     = "cmd"
req_id  = "request_id"
payload = "payload"

[cache]
enabled = true          # 生成本地缓存层

[[command]]
group      = "board"
initiator  = "client"
req_cmd    = 0x01
req_msg    = "LoginReq"
resp_cmd   = 0x81
resp_msg   = "LoginAns"
bind_field = "client_id"

# 心跳：客户端周期发送
[[command]]
group     = "board"
initiator = "client"
req_cmd   = 0x02
req_msg   = "HeartbeatReq"
resp_cmd  = 0x82
resp_msg  = "HeartbeatRes"
periodic  = "30s"       # 周期由契约声明

# 版本上报：客户端单向
[[command]]
group     = "board"
initiator = "client"
req_cmd   = 0x51
req_msg   = "VersionPushReq"
no_reply  = true

# 服务器主动下发
[[command]]
group     = "board"
initiator = "server"
req_cmd   = 0x20
req_msg   = "CommandReq"
resp_cmd  = 0xA0
resp_msg  = "CommandAns"
```

**运行期调整间隔**：

```go
rt.Scheduler().SetInterval("HeartbeatReq", 10*time.Second)
```

---

## 6. 多协议多服务

**适用**：一个进程内跑多个独立协议。

```text
configs/
├── device/
│   ├── device.proto
│   ├── device.server.toml
│   └── device.client.toml
└── stat/
    ├── stat.proto
    └── stat.server.toml
```

`configs/stat/stat.server.toml`：

```toml
port = 19401

[[command]]
group      = "stat"
initiator  = "client"
req_cmd    = 0x01
req_msg    = "LoginReq"
resp_cmd   = 0x81
resp_msg   = "LoginAns"
bind_field = "client_id"
```

启动顺序由 `depends` 决定：

```toml
# configs/device/device.server.toml
depends = ["stat-server"]      # 先启动 stat-server
```

用 `prism config check` 查看拓扑顺序。

---

## 附录：字段清单速查

### 顶层

```toml
proto   = "x.proto"        # 可选
app     = "x-server"       # 可选
type    = "server"         # 可选 server|client
port    = 19400            # 可选
target  = "x-server"       # client 必填
depends = ["a-server"]     # 可选
```

### `[[command]]`

```toml
group      = "x"           # 必填
initiator  = "client"      # 必填 client|server
req_cmd    = 0x01          # 必填
req_msg    = "LoginReq"    # 必填
resp_cmd   = 0x81          # 有应答时必填
resp_msg   = "LoginAns"    # 有应答时必填
no_reply   = false         # 可选：单向
bind_field = "client_id"   # 可选：登录身份
seq_field  = "seq"         # 可选：并发流水号
periodic   = "30s"         # 可选：周期任务
```

### `[envelope]`

```toml
message       = "Packet"   # 启用时必填
resp_cmd_mask = 0x80       # 可选
payload_kind  = "bytes"    # 可选 bytes|message|oneof|none
endian        = "be"       # 可选 be|le（仅二进制头）
```

### `[envelope.fields]`

```toml
cmd         = "cmd"        # 必填（整型或 enum）
req_id      = "req_id"     # 可选（整型或 string）
src_term_id = "src"        # 可选 uint32
dst_term_id = "dst"        # 可选 uint32
code        = "code"       # 可选 int32
payload     = "payload"    # 按 payload_kind
```

### `[transport]`

```toml
kind            = "udp"    # 可选 tcp|udp
magic           = [0xFE]   # 可选
tail            = [0x52]   # 可选
strip           = false    # 可选
cmd_in_protobuf = true     # 可选，需配 [envelope]
```
