# Prism

声明式物联网通讯框架。**一份 proto + 一份 TOML 声明**，生成协议胶水与可运行工程；业务只写 handler。

```
proto/ceis.proto + proto/ceis.toml
        │
        ▼  make prism
┌───────────────────────────────────────────────────┐
│ gen/<proto>/{client,server}/   z_*.go 协议胶水     │
│ cmd/{client,server}/main.go    可运行装配          │
│ handler/handlers.go            业务骨架            │
│ configs/{client,server}.toml   运行配置            │
│ prism_test/                    schema + 默认测试流 │
└───────────────────────────────────────────────────┘
```

## 七层结构

| 层 | 包 | 职责 |
| --- | --- | --- |
| L1 | `pkg/net` | 字节流 ↔ 完整帧（Wirer / Transport） |
| L2 | `pkg/frame` | 零拷贝定位命令号（Framer） |
| L3 | `pkg/session` | 连接、配对、寻址、有序关闭 |
| L4 | `pkg/interaction` | Context、中间件、Egress、Scheduler、Hook |
| L5 | `cmd/protoc-gen-prism` | TOML 路由表 → 代码生成 |
| L6 | `pkg/assembly` | 装配、配置、日志、观测面板 |
| L7 | 业务项目 | handler 实现 |

L(n) 只依赖 L(n-1)；`pkg/frame`、`pkg/session` 不 import protobuf。架构断言见 `internal/arch`。

## 快速开始

```bash
# 1. 构建生成器
make plugin

# 2. 协议项目（每个 proto 一份 TOML）
cd ceis-server
make gen     # protoc + protoc-gen-prism
make run     # 或直接跑二进制
```

两端独立构建时：

```bash
prism-test gen-client   # 只生成客户端
prism-test gen-server   # 只生成服务端
```

## 协议声明

一个协议的**全部声明**集中在一份 TOML：

```toml
[protocol]
roles      = ["client", "server"]
reply_mask = 0x80        # resp_cmd = req_cmd ^ reply_mask
framing    = "cmd16"

# 运行参数（生成两端 configs）
addr      = "127.0.0.1:19000"
timeout   = 5
log_level = "info"

[protocol.client]
device    = "DEVICE-001"
reconnect = "1s"
ui_addr   = "127.0.0.1:19101"

[protocol.server]
ui_addr   = "127.0.0.1:19100"

[[command]]
group      = "session"
initiator  = "client"
req_cmd    = 0x00
req_msg    = "loginReqDCPS"
resp_cmd   = 0x80
resp_msg   = "loginAnsDcps"
bind_field = "deviceSN"   # 登录身份字段

[[command]]
group     = "telemetry"
initiator = "client"
req_cmd   = 0x06
req_msg   = "DcpspTermStateV3Req"
no_reply  = true          # 单发不回

[[command]]
group     = "session"
initiator = "client"
req_cmd   = 0x03
req_msg   = "heartbeatReqDcps"
resp_cmd  = 0x83
resp_msg  = "heartbeatAnsDcps"
periodic  = "5s"          # 自动生成心跳任务

[[command]]
group     = "remote_cmd"
initiator = "server"
req_cmd   = 0xCC
req_msg   = "rcmdDcpsConfigReq"
resp_cmd  = 0x4C
resp_msg  = "rcmdDcpsConfigAns"
seq_field = "msgId"       # 按流水号并发配对
```

**生成期强校验**：消息存在性、`seq_field` 双端类型一致、命令号不重复、掩码一致性、分组白名单、应答完整性、`framing` 是否已实现。任一不满足，生成直接失败。

## 业务开发

生成的 `handler/handlers.go` 已列出全部方法，只填函数体：

```go
func (h *Handlers) DcpspOcpsStartOrderReq(c *interaction.Context, req *ceis.DcpspOcpsStartOrderReq) (*ceis.DcpspOcpsStartOrderAns, error) {
    id := h.newOrder(req.TerminalID)
    return &ceis.DcpspOcpsStartOrderAns{OrderID: id}, nil
}
```

业务对象里的能力：

| 能力 | 用法 |
| --- | --- |
| 主动下发 | `svc.RemoteCmd().XxxReq(ctx, peer, req)` |
| 按设备寻址 | `rt.To("DCPS-001")` |
| 在线判断 | `rt.Peer(device)` → `session.ErrOffline` |
| 定时任务 | `interaction.Task`（心跳已自动生成） |
| 观测 | `interaction.Hook` |

## 观测面板

```toml
[ui]
addr = "127.0.0.1:19100"
```

浏览器打开即见：

- **FRAMES**：请求/应答同行（`0x0A ⇄ 0x8A`），JSON 内容、收发时间、耗时、状态；列宽可拖
- **DEVICES**：在线设备卡、每台 BPM 与帧数
- **PULSE**：心跳 ECG 曲线、节拍刻度、抖动

面板只消费 `Hook`，不参与业务；`addr` 留空即不启动。

## 客户端重连

```toml
[service]
reconnect = "1s"   # "0" 关闭
```

断线后退避重拨（1s → 2s → 4s，上限 5s），成功后回调 `OnReconnect`，生成的 main 会自动重新登录并重挂心跳。

## 离线边界

框架只保证两件事，不做持久化补传：

1. 发送即判定：对端不在线返回 `session.ErrOffline`
2. 状态回调：`OnOnline(device)` / `OnOffline(device)`

持久化补传属于业务语义，未来作为独立扩展包接入。

## 命令

```bash
make plugin   # 构建 protoc-gen-prism
make build    # 编译框架
make test     # go test ./... -race
make arch     # 架构断言
```

## 明确不做

| 能力 | 说明 |
| --- | --- |
| `envelope` 分帧 | 需要 L1/L2 新实现，当前配置出来会报错 |
| 帧头身份 / 请求号配对 | 需要扩展 L3 |
| metrics / ratelimit / serialize | 属 L7，业务自行实现 |
| 生成 main / mock / sim | 业务项目里手写或由模拟器提供 |

## 目录

```
prism/
├── pkg/{net,frame,session,interaction,assembly}/   框架
├── internal/{ui,arch}/                            观测面板、架构断言
├── cmd/protoc-gen-prism/                          生成器
├── ceis-server/  ceis-client/                    示例业务（CEIS 充电协议）
└── docs/ARCHITECTURE.md                           架构基线
```

## License

MIT
