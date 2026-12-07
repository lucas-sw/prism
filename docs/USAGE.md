# Prism 使用手册

| 章节 | 内容 | 适合谁 |
| --- | --- | --- |
| [0. Quickstart](#0-quickstart) | 5 分钟跑通第一个服务 | 第一次用 |
| [1. 简介](#1-简介) | 框架做什么、架构与目录约定 | 想搞清原理 |
| [2. 关键字含义和用法](#2-关键字含义和用法) | 每个 TOML 键的完整参考 | 写契约时查阅 |
| [3. Usage](#3-usage) | 逐场景操作：增删字段/协议/服务、调用、缓存、DB、收发、钩子 | 日常开发 |

---

# 0. Quickstart

> 目标：从零到一个**能收发报文**的服务端，全程约 5 分钟。

## 0.1 准备（只做一次）

```bash
cd ~/workspace/prism
make cli && make plugin
export PATH="$PWD/.bin:$PATH"
echo 'export PATH="$HOME/workspace/prism/.bin:$PATH"' >> ~/.bashrc

# 内网必做：告诉 prism 自己的源码在哪
prism proxy ~/workspace/prism

prism doctor
```

**应该看到**全部 `✓`（`protoc` 后的官方推荐提示可忽略）。

### 用 go install 安装（GitLab 源）

模块路径是 `github.com/lucas-sw/prism`，实际托管在 GitLab，两者不一致会让 `go install` 失败。
用 git 的 `insteadOf` 重写即可（一次性配置）：

```bash
go env -w GOPRIVATE=github.com/lucas-sw/prism
go env -w GONOSUMDB=github.com/lucas-sw/prism
git config --global url."ssh://git@10.15.17.52:2222/dcpc/prism".insteadOf \
    "https://github.com/lucas-sw/prism"
```

```bash
go install github.com/lucas-sw/prism/cmd/prism@latest
prism doc web          # 打开 http://127.0.0.1:8099
```

> 已发布 tag `v0.0.1`。用 `@latest` 取最新版本，或 `@<commit>` 固定到某次提交。
>
> 安装版生成新工程时，`go.mod` 不含 prism 版本，`prism init` 会在「下一步」提示
> `go get github.com/lucas-sw/prism@latest`（已用 `prism proxy` 指向本地源码并写入
> `replace` 时不提示）。
>
> `insteadOf` 全局生效：配置后本机所有访问 `github.com/lucas-sw/prism` 的 git 操作都会转到 GitLab。
> 撤销：`git config --global --unset url."ssh://git@10.15.17.52:2222/dcpc/prism".insteadOf`

### 打开内置文档

```bash
prism doc web
```

```
prism 文档服务已启动

  打开   http://127.0.0.1:8099
  停止   Ctrl+C
```

浏览器打开该地址即可阅读**本文档的全部内容**（含安装、命令参考、工程范式）。
文档已嵌入 `prism` 二进制——**不需要源码目录，不需要网络**。

| 命令 | 用途 |
| --- | --- |
| `prism doc web` | 本机 8099 端口启动 |
| `prism doc web -addr 0.0.0.0:8099` | 允许同网段其他人访问 |
| `prism doc export ./site` | 导出静态站，丢到任意静态服务器 |
| `prism doc -h` | 查看帮助 |

## 0.2 建工程

```bash
mkdir -p ~/workspace && cd ~/workspace
prism init tutorial -m example.com/tutorial
```

```
✓ 初始化完成
  目录    /home/you/workspace/tutorial
  模块    example.com/tutorial
          由 -m 指定

  新创建（6）：
    go.mod
    main.go
    internal/common/consts.go
    internal/common/vars.go
    internal/common/errors.go
    internal/common/utils.go
```

`prism init` 的完整语义见 [CLI.md](CLI.md)。要点：位置参数是**目录**，
`-m` 才是 **module**；省略 `-m` 时取目录基名，已有 `go.mod` 时沿用其中的 module。

> 此时 `go build` 会失败——`main.go` 引用了尚未生成的 `apps/<app>/internal/bootstrap`，属正常。

## 0.3 加服务

服务 = `contracts/` 下的一组契约，没有额外的「新增服务」命令：

```
contracts/echo/
├── echo.proto            ★ 消息定义
└── echo.server.toml      ★ 命令表 + port（需要双端时再加 echo.client.toml）
```

写好契约后执行 `prism gen`，产出 `internal/pb/echo/`（消息 + 胶水）与
`apps/echo-server/`（controller / service / 装配壳）。

## 0.4 生成并运行（先用脚手架自带协议）

```bash
prism gen
```

**应该看到**：

```
✓ 生成完成：1 个协议、1 个服务
```

这一步补齐了四层结构：

```
apps/echo/
├── api.go                        对外接口（生成）
├── app_gen.go                    机械装配（生成）
├── controller/session/           协议入口（生成）
└── service/session/service.go    ★ 你的业务实现
```

```bash
go mod tidy
go build ./...
go run .
```

**应该看到**：

```json
{"level":"INFO","msg":"banner","app":"echo","role":"server","addr":"127.0.0.1:19700","commands":2,"steps":5}
{"level":"INFO","msg":"listen","addr":"127.0.0.1:19700","role":"server"}
```

另开终端确认端口：

```bash
ss -ltn | grep 19700
```

**到这里已经跑通了。** 想改成自己的协议，看第 3 章。

> `service/session/service.go` 里生成的空实现会返回 `not implemented` 错误。
> 填上业务逻辑就能真正应答——见 3.1。

## 0.5 内网环境的两类依赖（最容易混）

内网跑通需要**两类**依赖来源，缺一不可：

| 依赖 | 由谁负责 | 配置方式 |
| --- | --- | --- |
| `github.com/lucas-sw/prism` | prism | `prism proxy <本地目录>` |
| `google.golang.org/protobuf` 等 | Go 工具链 | `go env -w GOPROXY=...` |

```bash
# ① prism 自身
prism proxy ~/workspace/prism

# ② 第三方模块
go env -w GOPROXY=<你们的内部模块代理>,direct
go env -w GONOSUMDB=*          # 内部代理未接入校验库时需要
```

**完全离线**（连内部代理都没有）时用 vendor：

```bash
# 在有网机器上
go mod tidy && go mod vendor
# 把 vendor/ 带进内网，构建时
go build -mod=vendor ./...
```

## 0.6 验证连通的探针

在工程里新建 `cmd/probe/main.go`（不是生成文件，`prism gen` 不会覆盖）：

```go
// 最小客户端：真实 TCP + protobuf，验证协议是否连通
package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"time"

	echopb "example.com/tutorial/apps/echo/proto"
	"google.golang.org/protobuf/proto"
)

func send(c net.Conn, cmd byte, m proto.Message, out proto.Message) {
	body, _ := proto.Marshal(m)
	frame := make([]byte, 2, 3+len(body))
	binary.BigEndian.PutUint16(frame, uint16(1+len(body))) // 2 字节大端长度
	frame = append(frame, cmd)                            // 1 字节命令号
	frame = append(frame, body...)                        // protobuf 载荷
	c.Write(frame)

	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	var hdr [2]byte
	io.ReadFull(c, hdr[:])
	payload := make([]byte, binary.BigEndian.Uint16(hdr[:]))
	io.ReadFull(c, payload)
	proto.Unmarshal(payload[1:], out)
	fmt.Printf("  ← cmd=0x%02X %v\n", payload[0], out)
}

func main() {
	c, err := net.Dial("tcp", "127.0.0.1:19700")
	if err != nil {
		fmt.Println("连接失败:", err)
		return
	}
	defer c.Close()

	send(c, 0x01, &echopb.LoginReq{ClientId: "dev-001"}, &echopb.LoginAns{})
	send(c, 0x10, &echopb.ReportReq{DeviceId: "dev-001", TempC: 23.5}, &echopb.ReportAns{})
}
```

```bash
go run ./cmd/probe
```

**应该看到**：

```
  ← cmd=0x81 ok:true
  ← cmd=0x90 accepted:true
```

同时服务端出现：

```json
{"msg":"温度上报","device":"dev-001","temp_c":23.5}
{"msg":"frame","dir":"in","cmd":"0x10","msg_name":"ReportReq","client_id":"dev-001","outcome":"ok"}
```

---

# 1. 简介

## 1.1 Prism 做什么

**用一份 `.proto`（消息定义）+ 一份 `.toml`（命令表），生成 Go 双端的协议胶水代码。**

```
你的工作                          框架的工作
─────────                        ─────────
写 .proto  →  消息长什么样        生成 codec（编解码）
写 .toml   →  命令号 / 方向       生成 handler 接口
改 controller → 写业务            生成装配代码、连接管理、重连
```

它**不做**：服务发现、消息队列、业务编排、工作流、通用网关。

## 1.2 线上协议长什么样

```
┌──────────────┬────────────┬────────────────────┐
│ 2 字节长度    │ 1 字节命令号│ protobuf 载荷       │
│ （大端）      │ (0x00-0xFF)│                    │
└──────────────┴────────────┴────────────────────┘
```

极简。命令号只有 1 字节，所以**协议里最多 256 条命令**，超过 `0xFF` 会在生成期报错。

## 1.3 分层架构

| 层 | 包 | 职责 |
| --- | --- | --- |
| L1 传输 | `pkg/net` | 字节流 ↔ 完整帧（TCP / 进程内） |
| L2 分帧 | `pkg/frame` | 从帧体定位命令号与载荷，零拷贝 |
| L3 会话 | `pkg/session` | 连接、身份绑定、请求/应答配对 |
| L4 交互 | `pkg/interaction` | Context、Pipeline、Egress、Scheduler、Hook |
| L5 生成 | `internal/gen`（`prism gen` 进程内调用） | descriptor + configs 契约 → 胶水代码 |
| L6 装配 | `pkg/assembly` | 配置 + 生成物 → Runtime（Build 不联网） |
| L7 业务 | `apps/<svc>` | 你的业务代码 |

**约束**：L(n) 只依赖 L(n-1)。`pkg/frame`、`pkg/session` 禁止 import protobuf。

`pkg/cache`、`pkg/db` 是**横向可选**基础设施，与通信栈平行，L1–L5 不得 import 它们。

## 1.4 工程目录

```text
tutorial/
├── main.go                     [生成·首次] 只做一件事：app.MustRun(ctx)
├── prism.toml                  [你] 运行期配置：日志 / 端口 / 重连
│
├── apps/                       一个目录 = 一个服务
│   └── echo/
│       ├── app.go              [生成·首次] 生命周期：OnStart / OnStop
│       ├── app_gen.go          [生成] 机械装配
│       ├── api.go              [生成] 对外接口 + impler
│       ├── controller/<group>/ [生成] 协议入口，调 service
│       └── service/<group>/    [你] 业务实现
│
└── internal/
    ├── common/                 [生成·首次] consts / vars / errors / utils
    └── gen/                    [生成] 可 rm -rf 重建
        ├── p/prism.go          全局门面 p.Log / p.Svc<Name>
        └── app/run.go          进程装配、启停、优雅退出
```

## 1.5 谁改哪些文件

| 文件 | 所有者 | `prism gen` 的行为 |
| --- | --- | --- |
| `apps/<app>/proto/*.proto`、`*.toml` | **你** | 不碰 |
| `apps/<app>/internal/service/<group>/` | **你** | **永不覆盖** |
| `apps/<app>/internal/app.go` | **你** | 仅首次 |
| `prism.toml` | **你** | 只追加缺失的 `[services.*]` |
| `apps/<app>/internal/controller/<group>/` | 生成器 | 每次覆盖 |
| `apps/<app>/internal/api.go`、`app_gen.go` | 生成器 | 每次覆盖 |
| `apps/<app>/proto/*_prism.go`、`*.pb.go` | 生成器 | 每次覆盖 |
| `internal/gen/**` | 生成器 | 每次覆盖 |

> **只需记住**：`service/` 和 `app.go` 是你的，其余都是生成物。

## 1.6 版本要求

| 组件 | 最低 | 说明 |
| --- | --- | --- |
| Go | 1.21 | `log/slog` 自 1.21 引入 |
| protoc | 3.3 | `--go_opt` 自 3.3 引入（实测 3.2 及以下失败） |
| protoc-gen-go | v1.31.0 | |
| `.proto` 语法 | **仅 proto3** | proto2 语义不兼容，会直接拒绝 |

更高版本同样可用，CI 用 `1.21` + `stable` 双版本验证。

> protobuf 官方推荐 protoc ≥ 33.0（维护窗口），但 prism 只用到标准 `--go_out`，
> 实测 3.3 起即可，因此硬性下限取 3.3，官方推荐作为提示。

---

# 2. 关键字含义和用法

Prism 有两类 TOML，用途完全不同，**不要混**：

| 文件 | 位置 | 谁读 | 何时生效 |
| --- | --- | --- | --- |
| 服务契约 `<group>.{server,client}.toml` | `contracts/<group>/` | `prism gen` | 改完必须 `prism gen` |
| 运行期配置 `prism.toml` | 工程根 | 生成出的 `run.go`（运行期） | 改完重启即可，**不需要重新生成** |

## 2.1 服务契约 `<svc>.toml`

### `[prism]` —— 生成期协议声明

| 键 | 必填 | 取值 | 说明 |
| --- | --- | --- | --- |
| `roles` | ✅ | `["server"]` / `["client"]` / 两者 | 该协议要生成哪些端 |
| `framing` | ✅ | 仅 `"cmd16"` | 分帧方式；其他值直接报错 |

```toml
[prism]
roles   = ["server"]
framing = "cmd16"
```

### `[service]` —— 首次写入根 prism.toml 的地址

| 键 | 必填 | 说明 |
| --- | --- | --- |
| `role` | ✅ | `server` 或 `client` |
| `addr` | ✅ | server 为监听地址（`host:port`），client 为拨号目标 |

```toml
[service]
role = "server"
addr = "127.0.0.1:19700"
```

> `addr` 只在**首次** `prism gen` 时写入根 `prism.toml`。之后改端口请直接改根配置。

### 2.x `[envelope]` —— 自定义信封

默认用内置定长头信封（`session.DefaultHeaderCodec`）。若你的协议自带报文头，
在 TOML 里声明它，`prism gen` 会生成零反射的适配器。

关键在 **`payload_kind`**：它回答「哪个字段承载业务消息」——

| `payload_kind` | 报文形态 | codec 交付方式 |
| --- | --- | --- |
| `bytes`（默认） | 载荷是独立 `bytes` 字段 | 交给调用方按 `Cmd` 查表反序列化 |
| `message` | 载荷是具体消息字段 | 直接交付该消息 |
| `oneof` | 载荷是 `oneof` 分支 | 依命中的分支交付消息 |
| `none` | 无载荷字段（扁平协议） | 整条信封即业务消息 |

#### 形态 A：`bytes` 载荷（双重序列化）

```proto
message Packet {
  uint32 cmd = 1;
  uint32 request_id = 2;
  uint32 source_terminal_id = 3;
  uint32 target_terminal_id = 4;
  int32  code = 5;
  bytes  payload = 6;
}
```

```toml
[envelope]
message = "Packet"
resp_cmd_mask = 0x80

[envelope.fields]
cmd = "cmd"
req_id = "request_id"
src_term_id = "source_terminal_id"
dst_term_id = "target_terminal_id"
code = "code"
payload = "payload"
```

#### 形态 B：`oneof` 载荷（单层序列化，更省内存）

```proto
message Packet {
  uint32 cmd = 1;
  uint32 request_id = 2;
  uint32 source_terminal_id = 3;
  uint32 target_terminal_id = 4;
  int32  code = 5;
  oneof body {
    LoginReq  login_req  = 10;
    ReportReq report_req = 11;
  }
}
```

```toml
[envelope]
message = "Packet"
payload_kind = "oneof"
resp_cmd_mask = 0x80

[envelope.fields]
cmd = "cmd"
req_id = "request_id"
src_term_id = "source_terminal_id"
dst_term_id = "target_terminal_id"
code = "code"
payload = "body"      # oneof 的名字
```

生成 `Body: oneofBody(pkt.GetBody())`——oneof 的 `Get` 直接返回命中分支的消息。

#### 形态 C：扁平协议（无载荷字段）

命令号就是业务消息的普通字段，整条消息即载荷：

```toml
[envelope]
message = "Packet"
payload_kind = "none"

[envelope.fields]
cmd = "cmd"
req_id = "request_id"
src_term_id = "source_terminal_id"
dst_term_id = "target_terminal_id"
code = "code"
```

生成 `Body: session.EnvelopeBody{Msg: &pkt}`。

#### 生成的接口

| 方法 | 作用 |
| --- | --- |
| `Decode(frame)` | 解出信封消息并取出 `session.Envelope` |
| `Encode(env)` | 把 `Envelope` 写回信封消息并序列化 |
| `BuildReply(req, payload, code)` | 以请求为模板造应答（命令号 `req \| mask`，Src/Dst 互换） |

#### 校验（写文件前完成）

| 情况 | 报错 |
| --- | --- |
| `message` 指定的消息不存在 | `[gen:envelope] 在 proto 中找不到信封消息 "X"` |
| 固定字段名写错 | `[gen:envelope] 消息 Packet 中不存在字段 "nope"` |
| 固定字段类型不兼容 | `[gen:envelope] Packet.cmd 类型为 string，期望 uint32` |
| `payload_kind` 取值非法 | `[gen:envelope] payload_kind = "x" 无效` |
| `bytes` 形态但 payload 是 message | `[gen:envelope] ... 期望 bytes 或 string` |
| `oneof` 形态但 oneof 名不存在 | `[gen:envelope] 消息 Packet 中不存在字段 "body"` |
| `none` 形态却写了 payload | `[gen:envelope] payload_kind = none 时不应设置` |
| 只写 `resp_cmd_mask` 没写 `message` | `[gen:envelope] [envelope] 段缺少 message` |

#### 形态 D：二进制头（CRC 类协议）

当报文头**不是 protobuf 消息**，而是魔数 + 定长字段 + 校验和时，用
`[[envelope.binary_header]]` 逐字段描述字节布局：

```toml
[envelope]
endian = "be"          # be（默认）| le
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
field = "src_term_id"
type  = "u32"

[[envelope.binary_header]]
field = "dst_term_id"
type  = "u32"

[[envelope.binary_header]]
field = "code"
type  = "i32"

[[envelope.binary_header]]
field = "crc"
type  = "u16"
algorithm = "crc16-modbus"
covers    = "payload"     # full（默认，含头）| payload
```

| `field` | 含义 | 是否必需 |
| --- | --- | --- |
| `magic` | 魔数，解码时校验 | 否 |
| `cmd` | 命令号 | **必需** |
| `req_id` | 关联号 | 否 |
| `is_resp` | 应答标志 | 否 |
| `src_term_id` / `dst_term_id` | 终端 ID | 否 |
| `code` | 状态码 | 否 |
| `length` | 载荷长度（编码时自动填） | 否 |
| `crc` | 校验和 | 否 |
| `reserved` | 填充字节 | 否（可重复） |

| `type` | 宽度 |
| --- | --- |
| `u8` / `u16` / `u32` / `u64` | 1 / 2 / 4 / 8 字节 |
| `i32` | 4 字节有符号 |
| `bytes` | 由 `size` 指定 |

支持的校验算法：`crc16-modbus`（默认）、`crc16-ccitt`、`crc32-ieee`、`sum8`。
宽度必须与算法匹配（crc16 → `u16`，crc32 → `u32`，sum8 → `u8`）。

生成的 `BinaryHeaderCodec` 是纯字节布局，**完全不依赖 protobuf**：

```go
type BinaryHeaderCodec struct{}

func (BinaryHeaderCodec) DecodeHeader(frame []byte) (session.Header, []byte, error)
func (BinaryHeaderCodec) EncodeHeader(h session.Header, payload []byte) ([]byte, error)
func (BinaryHeaderCodec) ReplyHeader(req session.Header, code int32) session.Header
```

实测（22 字节头 + 12 字节载荷）：

```text
编码 34 字节, 头: be ef 00 11 00 00 00 2a 00 00 00 64 00 00 00 c8 00 00 00 00 0c ca
往返: cmd=0x11 reqID=42 src=100 dst=200 payload="payload-data"
篡改载荷后: [prism/session:header] checksum mismatch: got 0xcca, want 0xffff -> Hint: frame corrupted in transit
应答: cmd=0x91 isResp=true src=200 dst=100
```

**校验规则**：

| 情况 | 报错 |
| --- | --- |
| 同时写 `message` 与 `binary_header` | `[gen:envelope] 同时设置了 message ... -> Hint: 二进制头不使用 protobuf 消息` |
| 缺 `cmd` 字段 | `[gen:envelope] 缺少 field = "cmd"` |
| `type` 非法 | `[gen:envelope] type = "u128" 无效` |
| CRC 宽度与算法不符 | `[gen:envelope] crc 算法 crc32-ieee 需要 4 字节` |
| `magic` 的 value 超出宽度 | `[gen:envelope] value 超出 u16 范围` |
| `endian` 非法 | `[gen:envelope] endian = "x" 无效` |

#### 字段路径：支持嵌套

`[envelope.fields]` 的每个值都支持**点分路径**，用于「头再包一层」的协议：

```toml
[envelope]
message = "Packet"

[envelope.fields]
cmd         = "header.cmd"
req_id      = "header.req_id"
src_term_id = "header.src_term_id"
dst_term_id = "header.dst_term_id"
code        = "header.code"
payload     = "body"
```

对应 proto：

```proto
message Header {
  uint32 cmd = 1;
  uint32 req_id = 2;
  uint32 src_term_id = 3;
  uint32 dst_term_id = 4;
  int32  code = 5;
}
message Packet {
  Header header = 1;
  bytes  body   = 2;
}
```

生成零反射的点路径访问：

```go
// 解码
Cmd:   pkt.GetHeader().GetCmd(),
ReqID: pkt.GetHeader().GetReqId(),

// 编码（自动初始化中间层）
pkt := &nestedpb.Packet{}
pkt.Header = &nestedpb.Header{}
pkt.Header.Cmd = h.Cmd
pkt.Header.ReqId = h.ReqID
pkt.Body = payload
```

路径校验：中间层必须是 message 类型，叶子类型需与字段语义匹配；
任一段不存在都在生成期报错并指出是哪一级。

#### 分层说明

`pkg/session`（L3 会话层）只认识 `Cmd` / `ReqID` / `IsResp` 三个字段：

```go
type Header struct {
    Cmd    uint32
    ReqID  uint32
    IsResp bool
}
```

终端 ID、状态码等业务概念属于上层，经 `interaction.EnvelopeMeta` 透传：

```go
type EnvelopeMeta struct {
    Cmd, ReqID, SrcTermID, DstTermID uint32
    Code int32
}
```

这样 L3 不认识任何具体业务协议，换协议不影响会话层。

#### 业务层零耦合

`service/<group>/` 里**不出现任何 `Packet` 引用**。需要命令号/关联号/终端 ID 时：

```go
if meta, ok := interaction.EnvelopeMetaFrom(ctx); ok {
    // meta.Cmd / meta.ReqID / meta.SrcTermID / meta.DstTermID
}
```

不配置 `[envelope]` 时生成 `const envelopeConfigured = false`，行为与之前一致。

> **分层约束**：`pkg/session` 不 import 任何序列化库，因此
> `EnvelopeBody.Msg` 的类型是 `any`——上层按自己的协议断言。

### 2.w 主动作废会话与身份热重载

**升级补报的标准流程**

OTA 安装后需要「会话代号 +1 → 重新登录 → 按序补报」：

```go
// 1. 主动断开会话（触发 OnOffline、暂停周期任务）
if err := rt.Invalidate(ctx); err != nil {
    return err
}
// 2. 重连循环自动拨号 + 重新登录
// 3. 登录成功后触发 OnOnline、恢复周期任务
// 4. 在 OnOnline 回调里按序补发队列

rt := ... // Blueprint
OnOnline: func(clientID string) {
    // 会话已重建，补发队列
},
OnOffline: func(clientID string) {
    // 会话失效，暂停补发
},
```

**回调一致性**

| 事件 | `OnOffline` | `OnOnline` | 周期任务 |
| --- | --- | --- | --- |
| 首连断开 | ✅ | — | 暂停 |
| 重连成功 | — | ✅ | 恢复 |
| `Invalidate` 后断开 | ✅ | — | 暂停 |
| `Invalidate` 后重连成功 | — | ✅ | 恢复 |

**身份热重载**

板级配置变更后终端号变化时：

```go
rt.SetClientID(newTerminalID)   // 下一次拨号生效
rt.Invalidate(ctx)              // 触发重连，以新身份登录
```

`SetClientID` 仅客户端可用；空值报错。服务端身份由对端登录确定。

### 2.y 周期任务：注册时机与间隔语义

`periodic = "30s"` 声明周期任务。以下语义影响业务写法：

**注册时机**

任务必须在 `Start` 之前注册完毕：

```go
rt.RegisterTasks(tasks...)   // 必须在 Start 前
rt.Start(ctx)
```

生成器把契约里的 `periodic` 固化进 `Interval()` 返回值，并在 `Build` 阶段 `sched.Add` 注册。

**间隔优先级**

| 来源 | 优先级 |
| --- | --- |
| `sched.SetInterval(name, d)` 覆盖值 | **高** |
| `Task.Interval()` 返回值 | 低 |

- 每轮调度都会重新调用 `Interval()`，因此可实现动态间隔；
- 设置了覆盖值后 `Interval()` 不再被使用；
- `SetInterval(name, 0)` 或负数表示**取消覆盖**，回到 `Interval()`；
- 任务名不存在时返回 `ErrNoTask`。

**运行期调整间隔的标准写法**

```go
// 心跳间隔来自板级配置（联调 1s / 现场 30s）
if err := rt.Scheduler().SetInterval("HeartbeatReq", heartbeatInterval); err != nil {
    // 任务名写错或尚未注册
}
```

**暂停语义**

客户端配置了 `OnReconnect` 时，`Start` 后会先 `Pause()`，
登录成功（含重连后重新登录）才 `Resume()`——登录前不跑周期任务。

### 2.z `[transport]` —— 传输外壳

默认是 TCP + 2 字节大端长度前缀，命令号在帧首字节。若协议自带外壳（魔数、尾标记、
校验和）或整帧就是一个 protobuf 消息，用本节声明：

```toml
[transport]
kind = "udp"                      # tcp（默认）| udp
magic = [0xFE]                    # 首部固定字节
tail  = [0x52, 0x47, 0x4B, 0x41]  # 尾部标记 "RGKA"
strip = false                     # 交付上层前是否剥掉首尾
cmd_in_protobuf = true            # 命令号在 protobuf 字段里
```

| 键 | 取值 | 说明 |
| --- | --- | --- |
| `kind` | `tcp` / `udp` | UDP 为一报文一帧 |
| `magic` | 字节数组 | 首部魔数，不匹配则丢弃该帧 |
| `tail` | 字节数组 | 尾部标记，不匹配则丢弃该帧 |
| `strip` | 布尔 | `true` 时把首尾标记剥离后再交付 |
| `cmd_in_protobuf` | 布尔 | 整帧即消息，命令号由 `[envelope]` 解析 |

**生成物**：`apps/<app>/transport_gen.go`

```go
func Transport() pnet.Transport { return pnet.UDP{} }
func Wirer()     pnet.Wirer     { return pnet.DatagramWirer{Magic: []byte{0xfe}, Tail: []byte{...}} }
func Framer()    pframe.Framer  { return pframe.WholeBodyFramer{} }   // cmd_in_protobuf 时
```

`cmd_in_protobuf = true` 时**必须同时配置 `[envelope]`**，
否则框架无从得知命令号在哪个字段。

**校验**：

| 情况 | 报错 |
| --- | --- |
| `kind` 非法 | `[gen:transport] kind = "x" 无效` |
| `cmd_in_protobuf` 但无 `[envelope]` | `[gen:transport] cmd_in_protobuf = true 但未配置 [envelope]` |
| `strip = true` 但没有标记 | `[gen:transport] strip = true 但没有配置 magic 或 tail` |

### `[cache]` —— 是否生成本地缓存层

| 键 | 必填 | 说明 |
| --- | --- | --- |
| `enabled` | 否 | `true` 时生成 cache 层并注入句柄 |

```toml
[cache]
enabled = true
```

> 分片数、TTL、容量上限属**运行期**参数，在根 `prism.toml` 的 `[services.<name>]` 里配。

### `[db]` —— 是否生成数据层

| 键 | 必填 | 说明 |
| --- | --- | --- |
| `enabled` | 否 | `true` 时生成，**需要 `ddl/*.sql` 存在**，否则生成期报错 |
| `ddl_dir` | 否 | DDL 目录名，默认 `ddl` |

### `[[command]]` —— 命令定义（可多条）

| 键 | 必填 | 取值与校验 | 说明 |
| --- | --- | --- | --- |
| `group` | ✅ | 任意合法 Go 包名（小写字母、数字、下划线，不以数字开头） | 命令分组，即你的 service 名，决定 `controller/<group>/` 与 `service/<group>/` |
| `initiator` | ✅ | `client` / `server` | 谁发起这条命令 |
| `req_cmd` | ✅ | `0x00–0xFF` | 请求命令号，超界生成期报错 |
| `req_msg` | ✅ | proto 中的 message 名 | 必须逐字一致 |
| `resp_cmd` | 应答式必填 | `0x00–0xFF` | 应答命令号 |
| `resp_msg` | 应答式必填 | proto 中的 message 名 | |
| `no_reply` | 否 | `true` | 单向命令；此时**禁止**写 `resp_*` |
| `bind_field` | 否 | req 中的 **string** 字段 | 该字段绑定为连接身份 |
| `seq_field` | 否 | req 中的**整型**字段 | 并发请求的应答配对；resp 需同名同类型 |
| `periodic` | 否 | Go 时长如 `"5s"` | 周期任务；**必须 `initiator = "client"`** |

#### `group` 白名单与生成的注册方法

| `group` | 注册方法 | 典型场景 |
| --- | --- | --- |
| `session` | `RegisterSessionHandler` | 登录、心跳 |
| `telemetry` | `RegisterTelemetryHandler` | 上报、采集 |
| `order` | `RegisterOrderHandler` | 指令下发 |
| `remote_cmd` | `RegisterRemoteCmdHandler` | 远程控制 |

> `group` 决定目录 `controller/<group>/` 与 `service/<group>/`，**不能自定义**。

#### 命令号规划

- 请求用 `0x00–0x7F`，应答用 `0x80–0xFF`（约定，非强制）
- 同协议内**不得重复**
- 上限 `0xFF`（1 字节）

#### 四种典型写法

**① 请求-应答**

```toml
[[command]]
group     = "telemetry"
initiator = "client"
req_cmd   = 0x10
req_msg   = "ReportReq"
resp_cmd  = 0x90
resp_msg  = "ReportAns"
```

**② 单向通知**

```toml
[[command]]
group     = "telemetry"
initiator = "client"
req_cmd   = 0x11
req_msg   = "LogReq"
no_reply  = true
```

生成的客户端调用是 `err := Out.Telemetry().LogReq(ctx, req)`（无返回值）。

**③ 服务端下发**

```toml
[[command]]
group     = "order"
initiator = "server"
req_cmd   = 0x20
req_msg   = "RebootReq"
resp_cmd  = 0xA0
resp_msg  = "RebootAns"
```

**④ 登录 + 周期心跳**

```toml
[[command]]
group      = "session"
initiator  = "client"
req_cmd    = 0x01
req_msg    = "LoginReq"
resp_cmd   = 0x81
resp_msg   = "LoginAns"
bind_field = "client_id"

[[command]]
group     = "session"
initiator = "client"
req_cmd   = 0x02
req_msg   = "HeartbeatReq"
resp_cmd  = 0x82
resp_msg  = "HeartbeatAns"
periodic  = "5s"
```

### 生成期会拒绝的写法

| 报错 | 原因 |
| --- | --- |
| `[gen:group] "x" 不是合法的 group 名` | group 不能作为 Go 包名（如含 `-`、大写、数字开头） |
| `initiator must be client or server` | initiator 写错 |
| `code 0x100 ... exceeds framing "cmd16" limit` | 命令号超 1 字节 |
| `duplicate req_cmd 0x10` / `duplicate resp_cmd 0x81` | 命令号重复 |
| `message "X" is reused by command` | 同一消息被多条命令用 |
| `is no_reply but has a reply message` | `no_reply` 又写了应答 |
| `[gen:minimal-unit] ... 没有 bind_field` | server 端没有登录绑定 |
| `[gen:minimal-unit] ... 只保留一条` | 多条命令都写了 `bind_field` |
| `[gen:minimal-unit] ... periodic 但 initiator=server` | 周期任务只能 client 发起 |
| `[gen:syntax] proto2 不受支持` | 用了 proto2 |
| `[gen:config] ... 中存在未知键` | 键名拼错（会给出建议） |
| `seq_field must be integer` / `bind_field must be string` | 字段类型不符 |

## 2.2 运行期配置 `prism.toml`

### `[log]`

| 键 | 取值 | 默认 |
| --- | --- | --- |
| `level` | `debug` / `info` / `warn` / `error` | `info` |

### `[services.<name>]`

每个服务一节。`role=server` 与 `role=client` 的键不同：

| 键 | server | client | 说明 |
| --- | --- | --- | --- |
| `listen` | ✅ | — | 监听地址，如 `127.0.0.1:19700` |
| `dial` | — | ✅ | 拨号目标 |
| `client_id` | — | ✅ | **必填**，连接身份；缺失会在启动时报错 |
| `reconnect` | — | 否 | 断线重拨间隔如 `"1s"`；`"0"` 关闭 |
| `timeout` | 否 | 否 | 请求超时（秒），默认 5 |
| `cache` | 否 | 否 | 本地缓存 TTL，如 `"10m"` |
| `cache_max` | 否 | 否 | 缓存条目上限 |
| `cache_shards` | 否 | 否 | 缓存分片数 |

```toml
[log]
level = "info"

[services.echo]
listen = "127.0.0.1:19700"
timeout = 5

[services.echo-cli]
dial      = "127.0.0.1:19700"
client_id = "echo-cli-001"
reconnect = "1s"
```

> `client_id` 是**部署期身份**，同一份代码可部署多实例，所以放在这里而不是服务契约里。

## 2.3 两类的边界（最容易错的地方）

| 你想改 | 改哪里 | 要重新 gen 吗 |
| --- | --- | --- |
| 加一条命令 | 服务契约 `[[command]]` | ✅ 要 |
| 加一个字段 | 服务契约 `.proto` | ✅ 要 |
| 改端口 | 根 `prism.toml` 的 `listen` | ❌ 不要 |
| 改日志级别 | 根 `prism.toml` 的 `[log]` | ❌ 不要 |
| 改重连间隔 | 根 `prism.toml` 的 `reconnect` | ❌ 不要 |
| 改 client_id | 根 `prism.toml` | ❌ 不要 |

---

# 3. Usage

> 每个场景都是**可执行步骤 + 预期结果**。请按顺序做，每步确认输出。

## 3.1 增删字段

### 新增字段

**① 改 proto**，在 `ReportReq` 里加一行：

```proto
message ReportReq {
  string device_id = 1;
  double temp_c    = 2;
  string location  = 3;   // ← 新增
}
```

**② 生成并编译**：

```bash
prism gen
go build ./...
```

**应该看到**：无报错。新字段暂时没被使用，不影响编译。

**关键点**：字段编号一旦上线**不要改**，删除字段用 `reserved 3;` 保留编号。

### 删除字段

**① 删 proto 里的行** → `prism gen` → `go build`。

**应该看到**编译失败：

```
undefined: req.GetLocation
```

**② 按提示删掉业务里用到该字段的地方**，再 `go build` 通过。

> 报错位置**精确**，这正是 prism 让你「改协议必被提醒」的方式。

## 3.2 增删协议

一个协议 = 一个 `.proto` + 一个 `.toml`，对应**一条连接的独立命令号空间**。

### 新增

```bash
mkdir -p contracts/stat
# 写 contracts/stat/{stat.proto,stat.server.toml}（参考第 2 章）
prism gen
```

**应该看到**：`✓ 生成完成：2 个协议、2 个服务`，`go run .` 时出现**两条** `listen` 日志。

### 删除

```bash
rm -rf contracts/stat      # 契约是唯一事实来源
prism gen
```

**应该看到**：

```
⚠ 服务 stat 已不在工程中，保留 apps/stat 未删除
```

> prism **从不自动删除你的目录**。`prism.toml` 的残留段需要手工清理。

## 3.3 增删服务

### 同协议双端（一个进程跑 server + client）

```bash
# 在 contracts/echo/ 下再加一份 client 契约（target 指向 server 的 app 名）
$EDITOR contracts/echo/echo.client.toml
prism gen
```

**应该看到**：`internal/pb/echo/{server,client}/` 两套胶水 + `apps/echo-client/`。

`contracts/echo/echo.client.toml`：

```toml
app    = "echo-client"
type   = "client"
port   = 19700
target = "echo-server"
# …命令表与 server 端一致
```

`prism gen && go run .` 后应该看到：

```json
{"msg":"listen","addr":"127.0.0.1:19700","role":"server"}
{"msg":"dial","addr":"127.0.0.1:19700","role":"client","client_id":"echo-cli-001"}
```

> **启动顺序**固定：先同步启动全部 server，再并发启动 client。

### 删除

```bash
rm contracts/echo/echo.client.toml   # 删掉 client 契约即可
prism gen
```

## 3.4 服务间调用

服务 A 想调用服务 B 的业务方法（不是发协议包，而是进程内直调）。

**① 在 B 里声明契约**，新建 `apps/<b>/api/api.go`：

```go
package api

// API 由 B 的 controller 实现。
type API interface {
	Ping() string
}
```

**② 重新生成**：

```bash
prism gen
```

生成器扫描到 `type API interface` 后，在 `apps/<app>/internal/gen/p/prism.go` 里新增句柄 `p.Svc<B>.API`。

**③ 在 B 的 controller 里实现**：

```go
func (c *Controller) Ping() string { return "pong" }
```

**④ 在 A 中使用**：

```go
if p.SvcB != nil {
    fmt.Println(p.SvcB.API.Ping())
}
```

> `p.SvcB` 在 `p.Init` 之前是 `nil`，所以**必须判空**。

## 3.5 缓存读写

**① 在服务契约里开启**：

```toml
[cache]
enabled = true
```

**② 在根 prism.toml 配参数**：

```toml
[services.echo]
listen = "127.0.0.1:19700"
cache        = "10m"     # 默认 TTL
cache_max    = 10000     # 条目上限
cache_shards = 32        # 分片数
```

**③ `prism gen`** 后使用：

```go
if p.SvcEcho != nil {
    p.SvcEcho.Cache.Set("dev:001", []byte("online"))
    if v, ok := p.SvcEcho.Cache.Get("dev:001"); ok {
        fmt.Println(string(v))
    }
}
```

## 3.6 DB 读写

**① 先写 DDL**：`apps/<app>/ddl/schema.sql`

```sql
CREATE TABLE devices (
    id   TEXT PRIMARY KEY,
    temp REAL
);
```

**② 服务契约开启**：

```toml
[db]
enabled = true
```

**③ 根 prism.toml 配 DSN**：

```toml
[services.echo]
listen = "127.0.0.1:19700"

[db]
enabled    = true
dsn        = "data/echo.db"
log_sql    = false
```

**④ `prism gen`**，生成 `ddl/embed.go` 与 `db/` 层。

> 没有 `ddl/*.sql` 就开启 `[db]` 会在生成期报错——这是为了避免空数据层。

## 3.7 应答式发送（Call）

```go
ans, err := p.SvcEcho.Out.Telemetry().ReportReq(ctx, &echopb.ReportReq{
    DeviceId: "dev-001", TempC: 23.5,
})
if err != nil {
    // 超时 / 对端离线 / 业务错误
}
```

阻塞等待应答，超时由根配置的 `timeout` 控制（默认 5 秒）。

## 3.8 单向发送（Send）

协议里声明 `no_reply = true` 后，生成的方法**没有返回值**：

```go
err := p.SvcEcho.Out.Telemetry().LogReq(ctx, &echopb.LogReq{Text: "hello"})
```

服务端处理函数同样没有返回值：

```go
func (c *Controller) LogReq(ctx *interaction.Context, req *echopb.LogReq) error {
    return nil
}
```

## 3.9 登录与断连

### 登录

`bind_field = "client_id"` 让登录成功后**该连接**以此值登记身份：

```toml
[[command]]
group      = "session"
req_cmd    = 0x01
req_msg    = "LoginReq"
resp_cmd   = 0x81
resp_msg   = "LoginAns"
bind_field = "client_id"
```

**验证**：服务端日志里该帧已带 `client_id`：

```json
{"msg":"frame","dir":"in","cmd":"0x01","msg_name":"LoginReq","client_id":"dev-001","outcome":"ok"}
```

### 「登出」与断连

**Prism 没有登出命令。** 登出本质是业务语义；框架保证的是**连接断开时身份自动解绑**。

**验证**：起服务端 + 客户端，杀掉客户端，服务端应出现：

```json
{"msg":"offline","client_id":"echo-cli-001"}
```

内部链路：

```
TCP 断开 → Runtime.onDisconnect → Registry.Remove 自动解除身份绑定
                                → 周期任务暂停
                                → OnOffline 钩子
```

所以「在线设备列表」不需要手工维护。

> 若要业务上主动踢下线，自己定义一条命令，在 handler 里 `peer.Close()` 即可。

## 3.10 生命周期钩子

在 `apps/<app>/internal/app.go` 里：

```go
// OnStart 在运行时启动前回调。
func (s *Service) OnStart(ctx context.Context) error {
    if p.Log != nil {
        p.Log.Info("echo 启动")
    }
    // 初始化 DB、启动后台任务等
    return nil
}

// OnStop 在运行时停止后回调。
func (s *Service) OnStop(ctx context.Context) error {
    if p.Log != nil {
        p.Log.Info("echo 停止，开始清理")
    }
    return nil
}
```

**时序**：

```
启动：先同步启动全部 server → 再并发启动 client → 各服务 OnStart
停止：先停 Runtime（断开连接）→ 各服务 OnStop → p.Close()
```

按 `Ctrl+C` 可观察完整退出日志。

## 3.11 改协议后清理残留（必读）

`service/<group>/` 是**你的代码**，`prism gen` 永不覆盖。因此改协议后会残留旧方法。

**典型报错**：

```
apps/echo/service/session/service.go:29:75: undefined: pb.HeartbeatAns
```

**处理**：打开 `service/session/service.go`，删掉不再对应协议的方法即可。

| 场景 | controller/ | service/ |
| --- | --- | --- |
| 新增命令 | 自动更新 | **需手工加方法** |
| 删除命令 | 自动移除 | **需手工删方法** |
| 改签名 | 自动更新 | **需手工改方法** |

> 编译器会精确指出每一处，按提示改即可。

## 3.12 更多实战模式

特殊场景（临时对接第三方 X/Y、下线清单设计）见 [PATTERNS.md](PATTERNS.md)。
完整架构说明见 [ARCHITECTURE.md](ARCHITECTURE.md)。
