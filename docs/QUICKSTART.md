# 快速开始（内网环境）

> 本文所有命令都在内网实测通过，按顺序执行即可从零跑通一个可收发报文的服务。
> 预计耗时：首次 10–15 分钟（主要花在装工具）。

## 你将得到什么

一个 Go 工程：**一份 `.proto`（消息）+ 一份 TOML（命令号）** 生成协议胶水，
业务只写在 `controller/` 里，进程起来后可以真实收发二进制帧。

```
gateway/
├── main.go                    入口，不用改
├── prism.toml                 运行期配置：端口 / 重连 / 缓存 / 日志
├── apps/
│   └── device/
│       ├── app.go             装配壳，不用改
│       ├── controller/        ★ 你写业务
│       └── proto/
│           ├── device.proto   ★ 你写消息
│           ├── device.toml    ★ 你写命令表
│           ├── device.pb.go      机生，勿改
│           └── device_prism.go   机生，勿改
└── internal/
    ├── common/                全局基座，不用改
    └── gen/                   机生，可 rm -rf 重建
```

**你只需要动三个文件**（标 ★ 的），其余全部由工具维护。

---

## 前置条件

| 工具 | 版本 | 检查命令 |
| --- | --- | --- |
| Go | ≥ 1.21（更高版本同样可用） | `go version` |
| protoc | ≥ 3.21（更高版本同样可用） | `protoc --version` |
| protoc-gen-go | ≥ v1.31.0（更高版本同样可用） | `protoc-gen-go --version` |

### 内网速查（先看这四条）

内网跑通需要**两类**依赖来源，缺一不可，很多人在第二步卡住就是混了这两件事：

```bash
# ① 第三方模块（protobuf / toml …）—— 由 Go 工具链负责
go env -w GOPROXY=<你们的内部模块代理>,direct

# ② prism 自身 —— 由 prism 负责
prism proxy <本机 prism 源码目录>

# ③ 构建 prism 工具
cd prism && make cli && make plugin && export PATH="$PWD/.bin:$PATH"

# ④ 自检
prism doctor
```

| 依赖 | 由谁负责 | 配置 |
| --- | --- | --- |
| `github.com/lucas-sw/prism` | prism | `prism proxy` |
| `google.golang.org/protobuf` 等 | Go 工具链 | `GOPROXY` |

细节见下文；第三方模块见「第三方依赖：GOPROXY」小节。

内网没有外网时的安装方式：

```bash
# protoc：用系统包管理器，或从内部镜像站获取
sudo apt install -y protobuf-compiler     # Ubuntu/Debian

# protoc-gen-go：需要能访问模块代理（见「第三方依赖：GOPROXY」）
go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.31.0   # 最低版本，可装更新版本
```

### 模块来源：`prism proxy`

prism 自身是一个 Go 模块。**默认从 GitHub 获取**（`github.com/lucas-sw/prism`），
内网环境下请用 `prism proxy` 指定你们自己的来源，prism 不会内置任何第三方代理地址。

> ⚠️ `prism proxy` **只影响 prism 自身**。`protobuf`、`toml` 等第三方模块仍走
> Go 的 `GOPROXY`，见下文「第三方依赖：GOPROXY」小节。

```bash
# 查看当前设置
prism proxy

# 内网离线：指向本机的 prism 源码目录（最常用）
prism proxy /home/you/workspace/prism

# 有内部 Go 模块代理：填写代理地址
prism proxy http://goproxy.<你们的内网域名>

# 清除设置，恢复默认（GitHub）
prism proxy --unset
```

设置后 `prism init` 的行为：

| `prism proxy` 取值 | `go.mod` 表现 |
| --- | --- |
| 未设置（默认） | 只写 `require github.com/lucas-sw/prism`，从 GitHub 拉取 |
| 本地目录 | 额外写入 `replace ... => <该目录>`，完全离线可用 |
| http(s) 代理地址 | 不写 `replace`，由 `GOPROXY` 负责拉取 |

> 配置存在 `~/.config/prism/config.toml`（可用 `XDG_CONFIG_HOME` 改变位置），
> 属于当前用户，不影响其他项目。

### 第三方依赖：GOPROXY

`prism proxy` **只管 prism 自身**。你的工程还依赖 `protobuf`、`toml` 等第三方模块，
它们由 Go 的模块代理拉取，与 prism 无关——这是内网最容易混淆的一点：

| 依赖 | 由谁负责 | 配置方式 |
| --- | --- | --- |
| `github.com/lucas-sw/prism` | prism | `prism proxy <本地目录\|代理地址>` |
| `google.golang.org/protobuf` 等 | Go 工具链 | `go env -w GOPROXY=...` |

```bash
# 指向你们的内部模块代理（不要用公网代理，内网通常不通）
go env -w GOPROXY=<你的模块代理>,direct
go env -w GONOSUMDB=*          # 内部代理未接入校验库时需要
go mod tidy
```

**完全离线**（连内部代理都没有）时，用 vendor：

```bash
# 在一台能联网的机器上，于工程目录执行
go mod tidy && go mod vendor

# 把 vendor/ 一起带进内网，之后构建加 -mod=vendor
go build -mod=vendor ./...
```

---

## 第 1 步：获取 prism 源码

```bash
cd ~/workspace
git clone ssh://git@10.15.17.52:2222/dcpc/prism.git
# 或 HTTP：
# git clone http://thousands-of-thunderbirds.com:8090/dcpc/prism.git
```

## 第 2 步：构建工具并加入 PATH

```bash
cd ~/workspace/prism
make cli        # 产出 .bin/prism
make plugin     # 产出 .bin/protoc-gen-prism
export PATH="$PWD/.bin:$PATH"

# 建议写进 ~/.bashrc，否则每次新终端都要重新 export
echo 'export PATH="$HOME/workspace/prism/.bin:$PATH"' >> ~/.bashrc

# 自检
prism doctor
```

`prism doctor` 会逐项检查 go / protoc / protoc-gen-go / protoc-gen-prism，
缺什么会直接给出修复命令。

> ⚠️ 不要用 `go install ...@latest`。仓库尚未发布 tag，
> 内网也访问不到模块代理，请用上面的 `make` 方式。

## 第 3 步：创建工程

> 内网环境下，先在第 0 节用 `prism proxy /path/to/prism` 指定本机源码，
> 否则 `go.mod` 会去 GitHub 拉取 prism 模块而失败。

```bash
mkdir -p ~/workspace/gateway && cd ~/workspace/gateway
prism init example.com/gateway
```

输出会告诉你工程建在哪、模块来源是什么、以及下一步做什么：

```
✓ 已初始化工程 example.com/gateway
  位置    /home/you/workspace/gateway

  模块来源：go.mod 已写入 replace → /home/you/workspace/prism
            （由 prism proxy 指定；路径变了要重新设置）
```

**关于 `replace`**：

| 情况 | 结果 |
| --- | --- |
| 没设置 `prism proxy` | 不写 replace，从 GitHub 拉取 `github.com/lucas-sw/prism` |
| 设置为本地目录 | 写入 `replace github.com/lucas-sw/prism => <目录>`，离线可用 |
| 设置为 http(s) 代理 | 不写 replace，需要 `GOPROXY` 指向该代理 |

如果 prism 源码换了位置，重新执行一次 `prism proxy <新路径>` 即可。
若构建报 `TLS handshake` 或 `unknown revision v0.1.0`，说明当前是默认来源且
拉不到 GitHub，用 `prism proxy` 指到本地源码就能解决。

## 第 4 步：添加服务

```bash
prism add device --role=server --addr=127.0.0.1:19400
```

- `device` 是服务名，决定目录 `apps/device/`
- `--role=server` 表示监听方（`client` 表示拨号方）
- `--addr` 会写进契约，并在首次 `prism gen` 时成为 `prism.toml` 里的监听地址

此时 `apps/device/` 下是**占位协议**（Login/Heartbeat），下一步要换成你的。

## 第 5 步：写协议契约（两个文件）

这两个文件是 prism 的核心，务必先理解分工：

| 文件 | 回答什么问题 | 变更频率 |
| --- | --- | --- |
| `device.proto` | 消息**长什么样**：有哪些字段、什么类型 | 加字段时改 |
| `device.toml` | 消息**怎么走**：用哪个命令号、谁发起、要不要应答 | 加命令时改 |

两者靠**消息名**绑定：toml 里写 `req_msg = "ReportReq"`，
proto 里就必须存在 `message ReportReq`，名字**逐字一致**（区分大小写）。

### 5.1 写 `.proto`：消息定义

**① 文件位置和名字是固定的**

```
apps/device/proto/device.proto      ← 必须叫 <服务名>.proto，放在 apps/<服务名>/proto/ 下
```

**② 必须的三行头部**

```proto
syntax = "proto3";

package device;     // 习惯与服务名一致

option go_package = "example.com/gateway/apps/device/proto;devicepb";
```

- `go_package` **必填**，少写会在 `prism gen` 直接报错
- 格式固定为 `<模块名>/apps/<服务名>/proto;<包名>`
  - `<模块名>` 就是 `prism init` 时传的参数（这里是 `example.com/gateway`）
  - 包名习惯 `<服务名>pb`（这里是 `devicepb`），controller 里 import 时用

**③ 消息命名规则**

| 角色 | 推荐名字 | 说明 |
| --- | --- | --- |
| 请求 | `XxxReq` | 必须与 toml 的 `req_msg` 完全一致 |
| 应答 | `XxxAns` | 必须与 toml 的 `resp_msg` 完全一致 |

后缀只是约定（框架不强制），但**名字必须一字不差**，这是最常见的出错点。

**④ 字段编号规则**

- 从 `1` 开始，同一条消息内不能重复
- 字段一旦上线**不要改编号**，否则新老版本解析错位
- 删除字段用 `reserved 3;` 保留编号，不要复用

**⑤ 类型对照（proto → Go）**

| proto 类型 | Go 类型 | 说明 |
| --- | --- | --- |
| `string` | `string` | `bind_field` 要求是这个类型 |
| `uint32` / `uint64` / `int32` / `int64` | 同左 | `seq_field` 要求是整型 |
| `bool` | `bool` | |
| `double` | `float64` | |
| `bytes` | `[]byte` | |
| `repeated T` | `[]T` | 读取用 `GetXxx()` |
| 其他 `message` | `*T` | 嵌套消息 |

**⑥ 完整示例**

```proto
syntax = "proto3";

package device;

option go_package = "example.com/gateway/apps/device/proto;devicepb";

// 登录：client_id 之后会作为连接身份
message LoginReq  { string client_id = 1; }
message LoginAns  { bool ok = 1; }

// 业务：温度上报
message ReportReq {
  string device_id = 1;   // 设备号
  double temp_c    = 2;   // 温度
  uint64 ts_ms     = 3;   // 采集时间戳
}
message ReportAns {
  bool   accepted = 1;    // 是否接受
  string reason   = 2;    // 拒绝原因，accepted=true 时为空
}
```

> 注意：脚手架生成的 `device.proto` 里带有 `HeartbeatReq` / `HeartbeatAns`。
> 如果你不需要心跳，把这两个 message **和 toml 里对应的 `[[command]]` 一起删掉**，
> 并同步删掉 controller 里的 `HeartbeatReq` 方法，否则编译会报 `undefined`。

### 5.2 写 `.toml`：命令表

**① 四段固定结构**

```toml
[prism]          # 生成期读取
roles   = ["server"]     # 该协议要生成哪些角色；server=监听方, client=拨号方
framing = "cmd16"        # 目前只支持 cmd16（1 字节命令号）
name    = "device"       # 协议名，需与文件名一致

[service]        # 首次 gen 时写入根 prism.toml 的运行期配置
name = "device"
role = "server"
addr = "127.0.0.1:19400"

[protocol]       # 运行期协议参数
framing = "cmd16"
timeout = 5              # 请求超时（秒）

[log]
level = "info"
```

**② 每条命令一个 `[[command]]`，字段含义如下**

| 字段 | 必填 | 取值与校验 | 作用 |
| --- | --- | --- | --- |
| `group` | ✅ | `session` / `telemetry` / `order` / `remote_cmd` | 命令分组，决定生成的注册方法名 |
| `initiator` | ✅ | `client` / `server` | 这条命令由谁发起 |
| `req_cmd` | ✅ | **0x00–0xFF** | 请求命令号 |
| `req_msg` | ✅ | proto 中的 message 名 | 请求消息 |
| `resp_cmd` | 单向可省 | **0x00–0xFF** | 应答命令号 |
| `resp_msg` | 单向可省 | proto 中的 message 名 | 应答消息 |
| `no_reply` | 否 | `true` | 单向命令；此时**不能**写 `resp_cmd`/`resp_msg` |
| `bind_field` | 否 | req 中的 **string** 字段名 | 该字段值绑定为连接身份 |
| `seq_field` | 否 | req 中的**整型**字段，resp 需同名同类型 | 并发请求的应答配对 |
| `periodic` | 否 | Go 时长，如 `"5s"` / `"1m"` | 周期任务 |

`group` 与生成的注册方法对应关系：

| `group` | 注册方法 | 适用场景 |
| --- | --- | --- |
| `session` | `RegisterSessionHandler` | 登录、心跳、断线重连 |
| `telemetry` | `RegisterTelemetryHandler` | 上报、采集 |
| `order` | `RegisterOrderHandler` | 下发指令 |
| `remote_cmd` | `RegisterRemoteCmdHandler` | 远程控制 |

**③ 命令号规划建议**

- 请求用 `0x00–0x7F`，应答用 `0x80–0xFF`（框架不强制，但便于阅读与排查）
- 同一协议内命令号**不能重复**
- **不能超过 `0xFF`**：`cmd16` 的帧头只有 1 字节，`0x100` 会被生成期直接拒绝

**④ 主示例（登录 + 上报）**

```toml
[prism]
roles   = ["server"]
framing = "cmd16"
name    = "device"

[service]
name = "device"
role = "server"
addr = "127.0.0.1:19400"

[protocol]
framing = "cmd16"
timeout = 5

[log]
level = "info"

# 登录：client_id 绑定为连接身份
[[command]]
group      = "session"
initiator  = "client"
req_cmd    = 0x01
req_msg    = "LoginReq"
resp_cmd   = 0x81
resp_msg   = "LoginAns"
bind_field = "client_id"

# 温度上报
[[command]]
group     = "telemetry"
initiator = "client"
req_cmd   = 0x10
req_msg   = "ReportReq"
resp_cmd  = 0x90
resp_msg  = "ReportAns"
```

生成后可在 `apps/device/proto/device_prism.go` 看到对应接口：

```go
type SessionHandler interface {
	LoginReq(ctx *interaction.Context, req *LoginReq) (*LoginAns, error)
}
type TelemetryHandler interface {
	ReportReq(ctx *interaction.Context, req *ReportReq) (*ReportAns, error)
}
```

### 5.3 四种常见命令怎么写

**① 请求-应答（最常用，客户端发起）**

```toml
[[command]]
group     = "telemetry"
initiator = "client"
req_cmd   = 0x10
req_msg   = "ReportReq"
resp_cmd  = 0x90
resp_msg  = "ReportAns"
```

服务端实现 `ReportReq` 并返回 `ReportAns`；客户端拿到应答。

**② 单向通知（不需要应答）**

```toml
[[command]]
group     = "telemetry"
initiator = "client"
req_cmd   = 0x11
req_msg   = "LogReq"
no_reply  = true
```

此时**不能**写 `resp_cmd`/`resp_msg`，生成的是无返回值的处理函数。

**③ 服务端下发（反向命令）**

```toml
[[command]]
group     = "order"
initiator = "server"
req_cmd   = 0x20
req_msg   = "RebootReq"
resp_cmd  = 0xA0
resp_msg  = "RebootAns"
```

`initiator = "server"` 表示由服务端主动发出，客户端实现处理函数。
若该协议同时生成 client 端，就会得到对应的调用方法。

**④ 周期任务 + 身份绑定（登录/心跳）**

```toml
[[command]]
group      = "session"
initiator  = "client"
req_cmd    = 0x01
req_msg    = "LoginReq"
resp_cmd   = 0x81
resp_msg   = "LoginAns"
bind_field = "client_id"     # 登录成功后该连接以此身份登记

[[command]]
group     = "session"
initiator = "client"
req_cmd   = 0x02
req_msg   = "HeartbeatReq"
resp_cmd  = 0x82
resp_msg  = "HeartbeatAns"
periodic  = "5s"             # 每 5 秒自动发一次
```

**⑤ 需要并发配对时加 `seq_field`**

同一命令被并发调用、需要把应答对上号时：

```toml
[[command]]
group     = "telemetry"
initiator = "client"
req_cmd   = 0x12
req_msg   = "QueryReq"
resp_cmd  = 0x92
resp_msg  = "QueryAns"
seq_field = "msg_id"        # 要求 QueryReq.msg_id 与 QueryAns.msg_id 都是整型
```

### 5.4 `prism gen` 会拦下这些错误

| 报错 | 含义 |
| --- | --- |
| `group "xxx" not allowed (session\|telemetry\|order\|remote_cmd)` | `group` 不在白名单 |
| `initiator must be client or server` | `initiator` 写错 |
| `req_msg "Xxx" not found in device.proto` | toml 里的消息名在 proto 中不存在 |
| `duplicate req_cmd 0x10` | 命令号重复 |
| `message "Xxx" is reused by command` | 同一个消息名被两条命令使用 |
| `is no_reply but has a reply message` | `no_reply = true` 却写了应答 |
| `seq_field must be integer` | `seq_field` 指向的字段不是整型 |
| `bind_field must be string` | `bind_field` 指向的字段不是 string |
| `code 0x100 ... exceeds framing "cmd16" limit` | 命令号超过 `0xFF` |

### 5.5 两个「不会报错」的坑

1. **proto 里多写的 message 不会报错**，但如果没有在 toml 里加 `[[command]]`，
   它**不会生成任何出入站方法**。写完 proto 一定要回头检查 toml 是否覆盖了所有需要通信的消息。
2. **改了 proto 的消息名或删了字段后**，controller 里的旧方法会编译失败
   （`undefined: devicepb.HeartbeatReq`）。这是正常的，按新协议改 controller 即可。

## 第 6 步：生成代码

```bash
prism gen
```

```
✓ 生成完成：1 个协议、1 个服务
```

此时会多出 `device.pb.go`、`device_prism.go`、`internal/gen/{p,app}`。

生成的接口长这样（可在 `apps/device/proto/device_prism.go` 查看）：

```go
type TelemetryHandler interface {
	ReportReq(ctx *interaction.Context, req *ReportReq) (*ReportAns, error)
}
```

## 第 7 步：实现业务

编辑 `apps/device/controller/controller.go`：

```go
package controller

import (
	devicepb "example.com/gateway/apps/device/proto"
	"example.com/gateway/internal/gen/p"

	"github.com/lucas-sw/prism/pkg/interaction"
)

type Controller struct{ Out devicepb.ServerService }

func New(out devicepb.ServerService) *Controller {
	c := &Controller{Out: out}
	out.RegisterSessionHandler(c)      // session 组
	out.RegisterTelemetryHandler(c)    // telemetry 组 ← 新增命令要记得加
	return c
}

func (c *Controller) LoginReq(ctx *interaction.Context, req *devicepb.LoginReq) (*devicepb.LoginAns, error) {
	if p.Log != nil {
		p.Log.Info("设备登录", "client_id", req.GetClientId())
	}
	return &devicepb.LoginAns{Ok: true}, nil
}

func (c *Controller) ReportReq(ctx *interaction.Context, req *devicepb.ReportReq) (*devicepb.ReportAns, error) {
	if p.Log != nil {
		p.Log.Info("温度上报", "device", req.GetDeviceId(), "temp_c", req.GetTempC())
	}
	if req.GetTempC() > 200 {
		return &devicepb.ReportAns{Accepted: false, Reason: "温度超出量程"}, nil
	}
	return &devicepb.ReportAns{Accepted: true}, nil
}
```

> **日志用 `p.Log`，不是 `ctx.Log`**。`interaction.Context` 上没有日志方法。
> 加 `if p.Log != nil` 是为了安全地处理进程退出期间的空值。

## 第 8 步：构建与运行

```bash
go mod tidy          # 必须执行，否则构建会缺少 go.sum 条目
go build ./...
prism check          # ✓ 服务隔离检查通过
go run .
```

> **`go mod tidy` 不能跳过。** 新工程里 `github.com/BurntSushi/toml`、
> `google.golang.org/protobuf` 还没有 `go.sum` 条目，直接 `go build` 会报：
>
> ```
> main.go:8:2: github.com/BurntSushi/toml@v1.5.0: missing go.sum entry for go.mod file
> ```
>
> 而 `tidy` 本身需要能访问模块代理。若报
> `Get "https://proxy.golang.org/...": EOF`，说明需要配置内部模块代理（见下一节）。

启动成功的日志：

```json
{"level":"INFO","msg":"banner","app":"device","role":"server","addr":"127.0.0.1:19400","commands":2,"steps":5}
{"level":"INFO","msg":"listen","addr":"127.0.0.1:19400","role":"server"}
```

若看到 `bind: address already in use`，说明端口被占用（常见于上次进程没退干净）：

```bash
ss -ltnp | grep 19400        # 找到 PID
kill <PID>
# 或改根 prism.toml 里 [services.<name>] 的 listen
```

## 第 9 步：验证连通

先确认端口在监听：

```bash
ss -ltn | grep 19400
```

然后在**你自己的工程里**加一个一次性探针 `cmd/probe/main.go`
（它不是生成文件，不会被 `prism gen` 覆盖）：

```go
// cmd/probe/main.go —— 最小客户端：真实 TCP + protobuf，验证协议是否连通
package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"time"

	devicepb "example.com/gateway/apps/device/proto"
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
	c, err := net.Dial("tcp", "127.0.0.1:19400")
	if err != nil {
		fmt.Println("连接失败:", err)
		return
	}
	defer c.Close()

	send(c, 0x01, &devicepb.LoginReq{ClientId: "dev-001"}, &devicepb.LoginAns{})
	send(c, 0x10, &devicepb.ReportReq{DeviceId: "dev-001", TempC: 23.5}, &devicepb.ReportAns{})
	send(c, 0x10, &devicepb.ReportReq{DeviceId: "dev-001", TempC: 999}, &devicepb.ReportAns{})
}
```

```bash
go run ./cmd/probe
```

预期输出：

```
已连接 127.0.0.1:19400
  ← cmd=0x81 ok:true
  ← cmd=0x90 accepted:true
  ← cmd=0x90 reason:"温度超出量程"
```

同时服务端日志会出现：

```json
{"level":"INFO","msg":"温度上报","device":"dev-001","temp_c":23.5}
{"level":"INFO","msg":"frame","dir":"in","cmd":"0x10","msg_name":"ReportReq","client_id":"dev-001","outcome":"ok"}
{"level":"INFO","msg":"frame","dir":"out","cmd":"0x90","msg_name":"ReportAns","client_id":"dev-001","outcome":"ok"}
```

---

## 常见错误对照表

| 报错 | 原因 | 解决 |
| --- | --- | --- |
| `group "xxx" not allowed (session\|telemetry\|order\|remote_cmd)` | `group` 不在白名单 | 改成这四个之一 |
| `req_msg "Xxx" not found in xxx.proto` | toml 里写的消息名，proto 里没有 | 名字必须完全一致 |
| `code 0x100 ... exceeds framing "cmd16" limit` | 命令号超过 1 字节 | 命令号必须在 `0x00–0xFF` 之间 |
| `[gen:minimal-unit] ... 没有 bind_field` | server 端没有登录绑定命令 | 给登录命令加 `bind_field = "<req 里的 string 字段>"` |
| `[gen:minimal-unit] ... 只保留一条` | 多条命令声明了 `bind_field` | 只留登录那一条 |
| `[gen:syntax] proto2 不受支持` | 用了 proto2 语法 | 改为 `syntax = "proto3"`，去掉 `required` |
| `initiator must be client or server` | `initiator` 写错 | 只能填 `client` / `server` |
| `seq_field must be integer` / `bind_field must be string` | 字段类型不符 | 换类型正确的字段，或改 proto 字段类型 |
| `protoc-gen-prism: command not found` | `.bin` 不在 PATH | `export PATH="$PWD/.bin:$PATH"` |
| `TLS handshake` / `unknown revision v0.1.0` | 默认从 GitHub 拉取 prism 模块失败 | `prism proxy <prism源码目录>`，再重新 `prism init`；或手工加 `replace` |
| `missing go.sum entry for go.mod file` | 没执行 `go mod tidy` | 先 `go mod tidy`（需要模块代理） |
| `Get "https://proxy.golang.org/...": EOF` | 拉第三方模块（protobuf/toml）失败 | `go env -w GOPROXY=<内部代理>,direct`；完全离线用 `go mod vendor` |
| `unknown field HeartbeatS` / `undefined: HeartbeatReq` | 改了 proto，但 controller 里还有旧方法 | 删掉或改写旧方法 |
| `bind: address already in use` | 端口被占用 | `ss -ltnp \| grep <端口>` 找到进程 `kill`，或改根 `prism.toml` 的 `listen` |

## 改代码时要注意的三条

1. **改了 `.proto` 的消息名，必须同步改 `.toml` 的 `req_msg`/`resp_msg`**，否则生成期报错。
2. **新增了命令，`controller` 里要补对应方法**，并在 `New()` 里确保对应 `Register<Group>Handler(c)` 被调用。
3. **不要手改生成文件**（`*.pb.go`、`*_prism.go`、`internal/gen/**`），
   它们在每次 `prism gen` 时被覆盖；`internal/gen` 整体可以 `rm -rf` 后重建。

## 下一步

- 一个协议同时产出客户端与服务端：[docs/USAGE.md](USAGE.md)
- CLI 全部命令与选项：[docs/CLI.md](CLI.md)
- 分层与依赖红线：[docs/ARCHITECTURE.md](ARCHITECTURE.md)
