# Prism 架构

> 唯一有效的架构文档。

## 定位

通用物联网通讯框架：**声明式 proto + 声明式 TOML** → 生成协议胶水与可运行工程 → 业务只写 handler。

## 分层

```
┌─────────────────────────────────────────────────────────────┐
│ L7  业务      handler/{session,telemetry,order,remote_cmd}/  │
├─────────────────────────────────────────────────────────────┤
│ L6  装配      pkg/assembly      配置 → 实例（Build 不联网）  │
├─────────────────────────────────────────────────────────────┤
│ L5  生成      cmd/protoc-gen-prism   TOML+descriptor → 代码  │
├─────────────────────────────────────────────────────────────┤
│ L4  交互      pkg/interaction   Context·MW·Egress·Scheduler  │
├─────────────────────────────────────────────────────────────┤
│ L3  会话      pkg/session       配对·身份·有序关闭           │
├─────────────────────────────────────────────────────────────┤
│ L2  分帧      pkg/frame         零拷贝定位命令号             │
├─────────────────────────────────────────────────────────────┤
│ L1  传输      pkg/net           字节流 ↔ 完整帧体            │
└─────────────────────────────────────────────────────────────┘
```

L(n) 只依赖 L(n-1)，由 `internal/arch` 用 `go list -deps` 断言。

## 一次收发

### 入站

```
socket
 └─ L1.Split(r)          [2B len][body]
 └─ L2.Locate(body)      (cmd, payloadStart)   零拷贝
 └─ L3 分支
     ├─ m.IsReply(cmd) ─► seq = extractor(cmd, payload)
     │                    唤醒等待 {cmd, seq}
     └─ 否 ────────────► L4.Pipeline.Serve
                          ├─ Codec.Decode
                          ├─ middleware（单层）
                          ├─ handler
                          └─ Codec.Encode ─► L3 回包
```

### 出站

```
业务
 └─ Egress.Call(ctx, cmd, seq, payload)
     ├─ Codec.Seq(cmd, req)   编译期生成，无反射
     └─ L3.Call            等 {replyCmd, seq}
```

## 身份

`Peer.device` 是唯一身份来源：

| 角色 | 写入时机 | 来源 |
| --- | --- | --- |
| server | 登录成功 | `bind_field` 指向的字段 |
| client | Dial | `[service] device` |

## 声明与生成

一份 TOML 同时被两个读者消费：

```
proto/<name>.toml
├── [prism]                    生成器
│   ├── roles / reply_mask / framing
│   ├── [prism.client] [prism.server]
│   └── [[command]] × N
└── [service] [protocol] [log] [ui]   运行时（[ui] 仅观测端点）
```

生成器忽略运行时段，运行时忽略 `[prism]`/`[[command]]`。

### 生成期校验

| # | 规则 |
| --- | --- |
| 1 | `req_msg` / `resp_msg` 必须存在于目标 proto |
| 2 | `seq_field` 在请求与应答中均存在且类型一致 |
| 3 | `bind_field` 必须存在且为 string |
| 4 | `req_cmd` / `resp_cmd` 互不重复、互不相交 |
| 5 | `group` ∈ 白名单 |
| 6 | `resp_cmd == req_cmd ^ reply_mask` |
| 7 | `initiator` ∈ {client, server} |
| 8 | `framing` 必须已实现 |

### 产物

| 产物 | 说明 |
| --- | --- |
| `gen/<proto>/<role>/z_*.go` | 协议胶水，0444，内容不变不写 |
| `handler/<group>/handlers.go` | 业务骨架，存在即跳过 |
| `cmd/<role>/main.go` | 装配，DO NOT EDIT |
| `prism_test/z_*_schema.json` | 协议元数据 |
| `prism_test/z_*_default.flow.json` | 默认测试流，仅首次创建 |

## 红线

1. L(n) 只依赖 L(n-1)；`pkg/frame`、`pkg/session` 不 import protobuf
2. L3 不 `proto.Unmarshal` 业务消息；seq 由 wire 扫描提取
3. `Build` 严禁 Listen/Dial；网络副作用只在 `Start`
4. 有序关闭：停接收 → 等在途 → 停调度 → 关连接
5. 框架不反向依赖业务；核心不含面板（`TestFrameworkHasNoPanel` 断言无 `internal/ui`、无 `httptest`）

## 离线边界

框架只保证两件事：

1. **发送即判定**：对端不在线返回 `session.ErrOffline`
2. **状态回调**：`OnOnline` / `OnOffline`

持久化补传属业务语义，未来作为独立扩展包。

## 客户端重连

`[service] reconnect = "1s"`（`"0"` 关闭）：

1. 断线 → 退避重拨 1s → 2s → 4s，上限 5s
2. 拨通 → `Blueprint.OnReconnect`
3. 生成的 main 自动重新登录并重挂周期任务

## 观测

框架核心**只做后端**，不含任何面板实现：

| 能力 | 入口 | 说明 |
| --- | --- | --- |
| 帧事件 | `Blueprint.Hook` / `Runtime.Subscribe` / `Runtime.Hook` | 唯一事件流；默认实现输出结构化日志（周期命令走 `♥ pulse`） |
| 运行声明 | `Runtime.Run()` → `RunInfo` | 角色、地址、`Meta`/`Groups`/`Periodic`，日志与面板复用同一份声明 |
| 跨进程观测 | `Runtime.ToObserve()` | `[ui] addr` 生效后暴露只读 JSON：`/api/state`（状态）、`/api/events`（最近 500 帧）、`/api/meta`（命令声明） |
| 离线事件 | `interaction.Event{Dir:"leave"}` | 设备下线时推一条合成帧，订阅者据此立即撤卡 |

`[ui]` 只描述「是否暴露观测端点」：

```toml
[ui]
addr = "127.0.0.1:19300"   # 写完 addr 即等于 enabled = true
```

面板（Web 页面、图表、心跳曲线）属于工具层，见 `prismtt`（`prismtt serve`）。
metrics / ratelimit 由业务自行实现。

## 明确延后

| 能力 | 需要改动 |
| --- | --- |
| `envelope` 分帧 | L1 `PacketWirer` + L2 `EnvelopeFramer`；`Locate` 需返回结束位置 |
| 帧头身份 / `requestId` 配对 | L3 `Matcher` 与身份来源 |
| 持久化离线补传 | 独立扩展包 |

未实现的能力**配置出来会在生成期或启动期直接报错**，不会静默降级。

## 验证

```bash
make test    # go test ./... -race
make arch    # 分层断言
```
