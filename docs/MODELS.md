# Prism 核心模型

三张图：

- 消息发送模型
- 多服务隔离模型
- 多协议模型

最后是组件说明。

---

## 1. 消息发送模型

![消息发送模型](message-model.png)

### 业务只看两层

```text
业务 Handler
  → h.Session.Send / SendNoReply
  → interaction.Egress
```

业务不接触：

```text
seq
waiting map
frame
codec
TCP / UDP
```

### 发送链路

```text
Handler.Send(ctx, cmd, req, resp)
  → Session.target
       clientID 显式指定
       或 ctx 里的来源连接
       或本端连接
  → Egress.Call
       Codec.Encode(cmd, req) → payload
       timeout / retry / Hook
  → Peer.Call
       分配 seq（cmd32）
       注册 waiting[(replyCmd, seq)]
  → Peer.writeFrame
  → wire.Codec.WriteFrame
  → net.FrameIO.WriteScope
  → network
```

### 回程链路

```text
network
  → net.FrameIO.ReadScope
  → wire.Codec.ReadFrame
  → Peer.readLoop
  → 应答帧：deliver(replyCmd, seq)
  → waiting channel
  → Egress.Unmarshal(resp)
  → Handler 返回
```

### 核心机制

| 机制 | 说明 |
|---|---|
| `seq` | 由连接层分配，业务不可见 |
| `waiting[(replyCmd,seq)]` | 请求/应答配对表 |
| `cmd16` | 无 seq，同一命令单在飞 |
| `cmd32` | 有 seq，可并发、多路复用 |
| `SendNoReply` | 不分配 seq，不等待 |
| `Egress` | 编码、超时、重试、Hook |

对应代码：

```text
services/<svc>/handler/z_session.go     生成
pkg/interaction/egress.go               出站
pkg/session/peer_write.go               Call / Send
pkg/wire                                 帧与 Codec
```

---

## 2. 多服务隔离模型

![多服务隔离模型](service-isolation.png)

### 编译期

```text
services/A  ✕→ services/B       禁止直接 import
services/A  → app.B 接口        允许
services/B  → app.B 接口        允许
app         ✕→ services/*       禁止
handler     ✕→ internal/boot    禁止
```

`app` 只声明纯接口与全局指针，不 import `services/*`。

### 运行期

```text
A.handler
  → app.B.Method
  → （boot 注入的实现）
  → B.api
  → B.handler
```

注入发生在 `internal/boot`：

```go
app.B = bAPI
```

所以：

```text
A 不依赖 B 的实现
B 不知道调用方是谁
boot 是唯一装配者
```

`prism check` 会拦截：

```text
services/A import services/B
app import services/*
services/* import internal/boot
```

---

## 3. 多协议模型

![多协议模型](protocol-model.png)

### 分层

```text
业务 Handler
  ↑
pkg/interaction          Payload ↔ proto
  ↑
pkg/session              配对 / 分发
  ↑
pkg/wire.Codec           帧读写
  ↑
pkg/net.FrameIO          TCP 流 / UDP 数据报
  ↑
网络
```

### 内置协议

| codec | 特点 |
|---|---|
| `cmd16` | 1 字节命令号，无 seq，单在飞 |
| `cmd32` | 4 字节命令号 + seq，可并发 |
| `custom` | 业务实现 `WireCodec() wire.CodecFactory` |

`custom` 文件只实现：

```go
func WireCodec() wire.CodecFactory
func (codec) ReadFrame(r io.Reader) (wire.Frame, error)
func (codec) WriteFrame(w io.Writer, f wire.Frame) error
```

帧格式、魔数、CRC、加解密全部由业务决定。

### 同一 Handler，换协议

```text
Handler / Pipeline 不变
只换 [codec] 与 wire.Codec 实现
```

TCP / UDP 差异由 `net.FrameIO` 吸收：

```text
TCP：ReadScope 包住“一帧”的读
UDP：一次读一个数据报
```

payload 仍是 protobuf。

---

## 4. 组件说明

### 构建时

| 组件 | 输入 | 输出 | 不负责 |
|---|---|---|---|
| `cmd/prism` | 命令行 | 调用生成器 | 业务语义 |
| `internal/generate/pipeline` | 工程根 | 编排一次生成 | 具体代码 |
| `ir` | TOML / proto / SQL | `Project` | 写文件 |
| `codec` | `ProtoDesc` + routes | 命令号与线格式代码 | 业务 |
| `emitter` | `Project` | `[]Artifact`，纯内存 | 外部进程 |
| `protoc.go` | proto 文件 | `.pb.go` + descriptor | 业务 |
| `sink` | `[]Artifact` | 落盘 | 生成逻辑 |

### 运行时

| 组件 | 职责 | 红线 |
|---|---|---|
| `pkg/net` | TCP / UDP / FrameIO | 不解析协议 |
| `pkg/wire` | Frame / Codec | 不 import protobuf |
| `pkg/session` | 连接 / 身份 / 配对 / 派发 | 不拼帧、不解析载荷 |
| `pkg/interaction` | 消息、Pipeline、Hook、Egress | 不碰连接字节 |
| `pkg/assembly` | Config + Blueprint → Runtime | 不反向依赖业务 |
| `pkg/launcher` | 多服务启动顺序 | 不写业务 |

### 生成工程

| 组件 | 职责 | 归属 |
|---|---|---|
| `internal/pb` | 消息 + 命令号 | 生成 |
| `internal/boot/<svc>` | 单服务装配 | 生成 |
| `internal/boot` | 全进程装配 | 生成 |
| `services/<svc>/handler` | 业务 | 手写 |
| `services/<svc>/api.go` | 对外能力 | 生成/半生成 |
| `app` | 跨服务纯接口 | 生成 |
| `app/common` | 进程级日志 | 生成 |

### 横切与可选

| 组件 | 职责 |
|---|---|
| `pkg/trace` | trace_id / ctx |
| `pkg/log` | Builder / Sink |
| `pkg/observe` | Hook / Do / Counter |
| `pkg/cache` | 内存 KV |
| `pkg/db` | SQLite + Query |
| `pkg/jobs` | 可持久化任务 |
| `pkg/httpproxy` | 独立边缘文件代理 |

---

## 一句话

```text
消息模型：业务只调 Session；seq / 等待表 / 编解码在线程下面完成。
隔离模型：services 编译期互不 import；运行期经 app 接口 + boot 注入。
协议模型：协议差异止于 wire.Codec；Handler 不变。
```
