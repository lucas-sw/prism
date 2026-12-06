# Prism 架构基线

> 唯一有效的架构文档。历史设计稿已归档到 `docs/archive/`，不再作为需求依据。

## 定位

通用的物联网通讯框架：声明式 proto → 生成协议胶水代码与最小业务接口 → 业务只写 handler。

## 分层

| 层 | 包 | 职责 |
| --- | --- | --- |
| L1 | `pkg/net` | 字节流 ↔ 完整帧体（剥长度/CRC） |
| L2 | `pkg/frame` | 帧体 → `(cmd, payloadStart)`，零拷贝 |
| L3 | `pkg/session` | 配对表、XOR 应答识别、`Peer.device` 身份 |
| L4 | `pkg/interaction` | Context、单层中间件、Egress、Scheduler、Hook |
| L5 | `cmd/protoc-gen-prism` | `ceis.toml` 路由表 + proto 描述符 → `z_*.go` + 业务接口骨架 |
| L6 | `pkg/assembly` | `prism.toml` → 装配实例（Build 不联网） |

## 数据流与身份

```
身份：Peer.device（唯一来源）
  server：登录成功 → L3 Bind 写入
  client：Dial 时由 configs/*.toml 的 service.device 注入

入站 conn → L1.Split → L2.Locate → L3:
   seq := extractor(cmd, payload)
   if IsReply(cmd) → 唤醒 {replyCmd, seq}
   else → L4.Pipeline.Serve(Context{Cmd, Seq, Device, Payload})
            → Codec.Decode → middleware → handler → Codec.Encode → L3.Write

出站 business → Egress.Call/Send
        → Codec.Encode + Codec.Seq(cmd,req) → L3.Call(cmd, seq, payload)
        → 等待 {replyCmd, seq}（无 seq 则同命令单在途，重复返回 ErrInFlight）
```

## 红线

1. L(n) 只依赖 L(<n)；`pkg/frame`、`pkg/session` 不 import protobuf。
2. L3 不 `proto.Unmarshal` 业务消息；seq 由注册的 wire 扫描函数提取。
3. `Build`/`NewService` 严禁 Listen/Dial；网络副作用只在 `Start`。
4. 生成物 `z_*.pb.go`：`DO NOT EDIT` + 0444 + 内容不变不写；骨架 0644 存在即跳过。
5. 有序关闭：停接收 → 等在途 → 停调度 → 关连接。

## 离线边界

框架只保证两件事，不做持久化补传：

1. **发送即判定**：对端不在线时，`Send`/`Call` 直接返回 `session.ErrOffline`；`Runtime.Peer(device)` 也返回该错误。
2. **状态回调**：设备登录绑定成功触发 `OnOnline(device)`，断线触发 `OnOffline(device)`。

持久化离线补传（Outbox 等）属于业务语义，未来作为独立扩展包接入，不侵入 L1–L6。

## 客户端重连

`configs` 里 `service.reconnect = "1s"`（缺省 1s，`"0"` 关闭）：

1. 连接断开 → 退避重拨（1s → 2s → 4s，上限 5s）
2. 拨通后回调 `Blueprint.OnReconnect(ctx, peer)`
3. 业务在回调里重新登录；生成的 `main` 已自动完成重登录并重挂心跳

## 观测

框架只提供 `interaction.Hook`（默认 `assembly.NewSlogHook` 输出每帧一行）。
框架自带一个只读面板（`[ui] addr` 为空则关闭），展示 PULSE 心跳（ECG 曲线、BPM、抖动、击拍刻度）、分组谱线、实时帧与累计计数；
它只观察 `Hook` 事件，不参与业务。metrics / ratelimit / offline / 依赖注入仍属 L7。

## 声明与实现

一个协议 = **1 份路由表 + 2 份角色配置**：

| 文件 | 谁写 | 内容 |
| --- | --- | --- |
| `proto/ceis/ceis.toml` | 两端共同维护（协议契约） | 命令号、消息名、发起方、分组、配对字段 |
| `configs/ceis.client.toml` | 客户端作者 | 拨号地址、本端 device、framing、timeout、log |
| `configs/ceis.server.toml` | 服务端作者 | 监听地址、framing、timeout、log |

两端可由不同作者独立生成：

```bash
make gen-client   # 只出 gen/ceis/client
make gen-server   # 只出 gen/ceis/server
make gen          # 两端都出
```

**声明即契约**：TOML 里每声明一项，框架必须有对应实现；未实现的声明必须在启动/生成阶段立刻报错（如 `framing` 目前只支持 `cmd16`）。
`proto/ceis/ceis.proto` 保持纯净：不 import 任何框架 proto，可跨语言共享。

## 明确延后（不实现）

| 能力 | 触发条件 | 需要动的地方 |
| --- | --- | --- |
| `envelope` 分帧 | 接入带 Packet 信封的协议（如 OPSS） | L1 `PacketWirer` + L2 `EnvelopeFramer`；`Locate` 需返回结束位置 |
| 帧头身份 / `requestId` 配对 | 信封内含来源终端号或流水号 | L3 `Matcher` 与 `Peer.device` 来源 |
| 持久化离线补传 | 业务确有掉电不丢的需求 | 独立扩展包，不进 L1–L6 |

这些能力**当前一律不可用**，配置出来会在 `Build`/生成阶段报错，不会静默降级。

## 作为库使用

Prism 是纯库，不含业务代码。业务项目通过 `replace` 引用：

```
ceis-server/                 ceis-client/
├── go.mod  (replace example.com/prism => ../)
├── proto/ceis.proto + ceis.toml
├── configs/server.toml      ├── configs/client.toml
├── gen/ceis/server/         ├── gen/ceis/client/
├── handler/                 ├── handler/
└── cmd/server/              └── cmd/client/
```

生成器直接产出**可运行工程**，业务无需手写 main：

```
cmd/<role>/main.go      生成，DO NOT EDIT
handler/handlers.go     骨架，方法已按路由表列好，函数体归你
configs/<role>.toml     骨架，含 [ui] 面板端口
go.mod / Makefile       骨架
gen/<proto>/<role>/     z_*.go + 命令骨架
```

```bash
make gen     # protoc + protoc-gen-prism -role=<本端> -out .
make run     # 日志彩色、UI 自动起在 [ui].addr
```

路由表 `ceis.toml` 是两端共享的协议契约，其余文件各自所有。

## 测试资产

`make prism` 在项目根目录生成 `prism_test/`（可整目录删除）：

| 文件 | 内容 |
| --- | --- |
| `z_<proto>_schema.json` | 协议元数据：分组、路由、字段、示例值 |
| `z_<proto>_default.flow.json` | 按路由特征拼装的默认测试流（登录/心跳/单向/并发配对） |

生成器同时产出 `NewMessage(cmd)` 编译期工厂，供测试沙箱构造消息，零反射。

## 验证

```bash
make prism        # protoc 一次调用产出 pb+描述符 → 生成双端 → 编译
make prism test   # go test ./... -race
make prism demo   # 双端演示
```

生成器直接使用：

```bash
protoc-gen-prism -descriptor=.bin/ceis.desc [-config=proto/ceis/ceis.toml] [-role client|server] [-out gen] [-v]
```

`-config` 可省略：按 `<proto>.toml` 或 `proto/<proto>.toml` 推导，找不到则报错；
`-out` 默认 `gen`；`-v` 打印每个文件的 `+新增 / =未变 / *骨架新建 / -骨架保留`。
