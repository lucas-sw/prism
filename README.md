<div align="center">

<img src="docs/logo.png" width="96" height="96" alt="Prism">

# Prism

**声明式物联网通讯框架**

一份 proto + 一份 TOML，生成协议胶水与可运行工程。核心只做后端，观测面板在同组织的 `prismtt` 工作台里。

你只写业务逻辑，框架负责其余全部。

[English](README.md) · [简体中文](README.zh-CN.md) · [观测工作台](https://github.com/lucas-sw/prismtt)

[![Go](https://img.shields.io/badge/Go-1.21+-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![License](https://img.shields.io/badge/license-MIT-blue)](LICENSE)
[![CI](https://github.com/lucas-sw/prism/actions/workflows/ci.yml/badge.svg)](https://github.com/lucas-sw/prism/actions/workflows/ci.yml)
[![Tests](https://img.shields.io/badge/tests-8%20packages%20passing-brightgreen)]()

[安装](docs/INSTALL.md) · [CLI](docs/CLI.md) · [使用指南](docs/USAGE.md) · [快速开始](#快速开始) · [架构](#架构设计) · [示例](#示例ogcp) · [观测](#观测) · [设计取舍](#设计取舍)

</div>

---

## 30 秒安装

```bash
curl -fsSL https://raw.githubusercontent.com/lucas-sw/prism/main/scripts/install.sh | bash
prism doctor    # 检查环境，缺什么给什么修复命令
```

需要 **Go 1.21+** 与 **protoc 3.21+**，无其他依赖。详见 [安装指南](docs/INSTALL.md)。

---

## 一分钟看懂

```toml
# apps/demo/proto/demo.toml —— 协议契约：命令号 / 路由 / 分帧
[prism]
roles   = ["client", "server"]
framing = "cmd16"

[[command]]
group     = "remote_cmd"
initiator = "server"
req_cmd   = 0x40                 # 任意命令号，无掩码约束
req_msg   = "RemoteStartReq"
resp_cmd  = 0xC0
resp_msg  = "RemoteStartAns"
seq_field = "request_id"         # 并发请求按流水号配对
# periodic = "3s"                # 填上就是定时任务，框架自动推
```

```go
// apps/demo/controller/controller.go —— 业务只写这里
func (c *Controller) RemoteStartReq(ctx *interaction.Context, req *demo.RemoteStartReq) (*demo.RemoteStartAns, error) {
    p.Log.Info("启动", "req_id", req.GetRequestId())
    return &demo.RemoteStartAns{RequestId: req.GetRequestId(), Accepted: true}, nil
}
```

```bash
prism gen     # protoc + 协议胶水 + internal/gen 装配层
prism check   # 5 条单向 DAG 隔离红线
go build ./... && go run .
```

---

## 为什么

写给设备端和服务端的协议胶水，通常是这样的循环：

```
改 proto → 手抄命令号 → 手写编解码 → 手写配对 → 手写重连 → 手写日志 → 出 bug → 回到第一步
```

Prism 把这一圈压成一次代码生成。你只需要声明**协议长什么样**，剩下的链路由框架生成：

```toml
[[command]]
group     = "remote_cmd"
initiator = "server"
req_cmd   = 0x40
req_msg   = "RemoteStartTransactionReq"
resp_cmd  = 0xC0            # 任意指定，不必是掩码关系
resp_msg  = "RemoteStartTransactionAns"
seq_field = "request_id"    # 并发请求按业务流水号配对
```

---

## 架构设计

### 分层

```
┌──────────────────────────────────────────────────────────────────┐
│  L7  业务          apps/<svc>/{controller,service,utils}           │
├──────────────────────────────────────────────────────────────────┤
│  L6  装配          pkg/assembly   配置 → 实例，Build 不联网        │
├──────────────────────────────────────────────────────────────────┤
│  L5  生成          protoc-gen-prism   TOML + descriptor → 代码     │
├──────────────────────────────────────────────────────────────────┤
│  L4  交互          pkg/interaction  Context · 中间件 · Egress · Hook│
├──────────────────────────────────────────────────────────────────┤
│  L3  会话          pkg/session      配对表 · 身份 · 有序关闭        │
├──────────────────────────────────────────────────────────────────┤
│  L2  分帧          pkg/frame        零拷贝定位命令号                │
├──────────────────────────────────────────────────────────────────┤
│  L1  传输          pkg/net          字节流 ↔ 完整帧体               │
└──────────────────────────────────────────────────────────────────┘
        L(n) 只依赖 L(n-1)，由 archtest 编译期断言
```

### 一次收发的完整链路

```
                    ┌──────────── 出站 ────────────┐
业务  ──►  Egress.Call(cmd, seq, payload)
              │
              ├─ Codec.Seq(cmd, req)        // 编译期生成，零反射
              └─ L3.Call ──► 等 {replyCmd, seq}

                    ┌──────────── 入站 ────────────┐
socket ──► L1.Split          // 剥长度前缀，交出完整帧体
        ──► L2.Locate        // 零拷贝取 cmd + payloadStart
        ──► L3 分支
              ├─ IsReply(cmd)?  ──► 唤醒等待者
              └─ 否              ──► L4.Pipeline
                                      ├─ Codec.Decode
                                      ├─ middleware（单层，无洋葱）
                                      ├─ handler
                                      └─ Codec.Encode ──► 回包
```

### 关键决策

<table>
<tr><td width="180"><b>零反射</b></td><td>

`Codec.Seq(cmd, msg)` 由生成器直接产出类型断言，不用 `reflect` 取 `msgId`。

</td></tr>
<tr><td><b>单层中间件</b></td><td>

只有一层 `Middleware`，不做 raw/typed 双层洋葱——调用链一眼看穿。

</td></tr>
<tr><td><b>Build 不联网</b></td><td>

`assembly.Build` 只做校验与装配，Listen/Dial 全在 `Start`；可测试、可预览。

</td></tr>
<tr><td><b>身份单一来源</b></td><td>

`Peer.device` 是唯一身份：服务端由登录 `bind` 写入，客户端由配置注入。

</td></tr>
<tr><td><b>观测即插拔</b></td><td>

唯一钩子 `Hook`，面板、日志、业务指标都挂在它上面，不进核心；框架本身不带前端。

</td></tr>
</table>

---

## 快速开始

环境准备见 [安装指南](docs/INSTALL.md)，或直接：

```bash
curl -fsSL https://raw.githubusercontent.com/lucas-sw/prism/main/scripts/install.sh | bash
```

本地克隆体验示例（两个示例，全部由 `prism` 工具生成）：

```bash
git clone git@github.com:lucas-sw/prism.git
cd prism && make cli plugin        # 构建 prism CLI 与代码生成器

# 单服务：登录 + 回显（真实 TCP 端到端测试）
cd example/single-service && make test

# 多服务：5 个物理隔离服务 + 跨服调用 + 故障自愈
cd example/multi-service && make test
```

**从零新建一个多服务工程**（全部由工具生成）：

```bash
mkdir myservice && cd myservice
prism init example.com/myservice
prism add ceis --role=server --cache --addr=127.0.0.1:19100
prism add ogcp --role=client --addr=127.0.0.1:19100
prism gen                      # 生成 apps/*/proto 胶水 + 全局装配
make build && go test ./...     # 编译并跑端到端
```

生成后只需在 `apps/<svc>/{app.go,controller}` 写业务逻辑；目录结构、协议胶水与
`internal/gen`（`p` 门面 + `app` 装配）全部由 `prism gen` 维护。

---

## 一份 TOML 管生成，一份管运行

```
apps/ogcp/proto/ogcp.toml          ← 生成器读：角色、分帧、命令路由
├── [prism]   roles / framing
└── [[command]] × N

prism.toml                          ← 运行时读：拓扑、端口、缓存、日志
├── [log] level
└── [services.<name>] listen / dial / reconnect / cache
```

编译期契约与运行期配置分离：改协议改前者，改部署改后者，`prism gen` 后再启动。

| 声明 | 作用 |
| --- | --- |
| `req_cmd` / `resp_cmd` | 命令号与应答号 |
| `no_reply = true` | 单向消息，不等应答 |
| `bind_field` | 登录报文里的身份字段 |
| `seq_field` | 并发配对用的业务流水号 |
| `periodic = "3s"` | 自动生成定时任务（心跳等） |

生成期会做 **7 项强校验**（消息存在、seq 类型一致、命令号唯一、分组白名单、应答完整性…），任何一条不满足直接失败。

---

## 生成的产物

```
myservice/
├── main.go                   仅调用 internal/gen/app.Run(ctx)
├── prism.toml                运行期拓扑（端口/重连/缓存/日志）
├── apps/ogcp/                目录即服务
│   ├── app.go                极薄装配壳
│   ├── proto/                ogcp.proto + ogcp.toml + 生成胶水
│   ├── controller/           入站处理（按业务拆文件）
│   ├── api/                  [按需] 跨服契约 type API interface
│   ├── service/              [按需] 重业务引擎
│   └── utils/                [按需] 本服工具
└── internal/
    ├── common/               consts / vars / errors / utils
    └── gen/{p,app}           全局门面 + 全局装配（100% 机生）
```

业务只写 controller 方法：

```go
// apps/ogcp/controller/order.go
func (c *Controller) StartTransactionReq(ctx *interaction.Context, req *ogcp.StartTransactionReq) (*ogcp.StartTransactionAns, error) {
    tx := c.Engine.NextTx(req.GetConnectorId(), req.GetMeterStartWh())
    p.Log.Info("业务: 开始交易", "tx", tx.ID, "meterStart", req.GetMeterStartWh())
    return &ogcp.StartTransactionAns{TransactionId: tx.ID}, nil
}
```

---

## 观测

框架核心是纯后端：不带 Web 页面、不带静态资源。它只提供三样东西：

```toml
[ui]
addr = "127.0.0.1:19300"    # 可选：暴露只读观测端点
```

| 能力 | 入口 |
| --- | --- |
| 帧事件流 | `Runtime.Subscribe(hook)` / `Blueprint.Hook` |
| 协议声明 | `Runtime.Run()`（角色、`Meta`、`Groups`、`Periodic`） |
| 跨进程状态 | `GET /api/state`（`[ui] addr` 生效时） |

面板是工具层的事：用同组织的 [prismtt](https://github.com/lucas-sw/prismtt)：

```bash
prismtt serve -observe http://127.0.0.1:19300/api/state
```

请求/应答同行、实时载荷、RTT、心跳曲线都在那里。`addr` 留空则完全关闭观测端点。

---

## 示例

仓库保留两个示例，**目录结构与生成代码全部由 `prism` 工具产出**，
业务逻辑写在 `apps/<svc>/{controller,service,utils}`（工具首次生成骨架，之后不再覆盖）。

### 单服务：`example/single-service`

一个 `echo` 服务：登录 + 回显。展示最小可用工程与真实 TCP 端到端测试。

```bash
cd example/single-service
make gen && make check && make test
```

### 多服务：`example/multi-service`

3 个物理隔离服务，展示完整重服务形态（`api/` + `controller/` + `service/` + `utils/`）
与轻服务形态，并覆盖同协议派生实例、缓存、跨服调用与故障自愈：

| 服务 | 角色 | 形态 | 职责 |
| --- | --- | --- | --- |
| `ceis` | server + cache | 重服务：`api/` + `controller/`(多文件) + `service/telemetry/` + `utils/` | 设备接入：上报落缓存、转发云端、跨服下发接口 |
| `ogcp` | client | 轻服务：`app.go` + `proto/` + `controller/` | 云连接：转发、接收控制并经 `p.SvcCeis.API` 下发 |
| `ogcp_backup` | client（派生） | 仅 `app.go` + `controller/`，复用 `apps/ogcp/proto` | 备云连接，连接与状态独立 |

```bash
cd example/multi-service
make check    # 单向 DAG 红线
make test     # 3 个端到端用例（-race，< 2s）
make regen    # 二次生成幂等校验
```

端到端用例：主链路（上报/单向遥测/转发/云端控制下发）、
**备云冷启动断网自愈**、**ceis 端口冲突致命退出**、**优雅退出**。

---

---

## 对比

同样一份协议，用 Prism 和手写的差别：

<table>
<tr><th width="160"></th><th>手写</th><th>Prism</th></tr>
<tr><td><b>命令号常数</b></td><td>手抄 + 注释对齐，改协议要全局搜</td><td>TOML 一处声明，生成常量</td></tr>
<tr><td><b>编解码</b></td><td>每个命令写 <code>proto.Marshal</code> 分支</td><td><code>Codec.Decode/Encode</code> 生成器直出</td></tr>
<tr><td><b>请求应答配对</b></td><td>自建 <code>map[seq]chan</code>，易漏清理</td><td>L3 内置扫描与唤醒</td></tr>
<tr><td><b>并发流水号</b></td><td>反射取 <code>msgId</code> 或手写 switch</td><td><code>seq_field</code> 声明 → 类型断言</td></tr>
<tr><td><b>心跳</b></td><td>手写 ticker + 重连后重挂</td><td><code>periodic</code> + <code>OnReconnect</code></td></tr>
<tr><td><b>断线重连</b></td><td>散落在业务里的重拨逻辑</td><td>配置一行 <code>reconnect</code></td></tr>
<tr><td><b>观测</b></td><td>自己加日志，格式各不相同</td><td>统一 <code>Hook</code> + <code>prismtt</code> 工作台</td></tr>
<tr><td><b>协议错误</b></td><td>运行时才发现配对不上</td><td>生成期 7 项校验拦截</td></tr>
</table>

## 何时该用 Prism

<table>
<tr><td width="60">✅</td><td>

- 二进制协议（`proto` + 命令号 + 长度前缀）
- 一个协议要同时实现客户端和服务端
- 需要请求应答配对、心跳、并发流水号
- 调试期希望"看得见"线缆上发生了什么

</td></tr>
<tr><td>❌</td><td>

- 纯 HTTP/JSON API（用 OpenAPI 更合适）
- 只有单向广播、没有配对需求
- 协议是外部标准且已有成熟实现（如 MQTT、OPC UA）

</td></tr>
</table>

## 设计取舍

<table>
<tr><td width="200"><b>做</b></td><td>

- 生成协议胶水、装配、配置、业务骨架
- 声明式路由 + 编译期校验
- 纯后端观测（事件流 + 只读端点），面板交给 `prismtt`
- 客户端断线退避重连

</td></tr>
<tr><td><b>不做</b></td><td>

| 能力 | 原因 |
| --- | --- |
| `envelope` 分帧 | 需要 L1/L2 新实现，配出来直接报错 |
| 帧头身份 / 请求号配对 | 需要扩展 L3 的 Matcher |
| metrics / ratelimit / serialize | 属 L7，业务自行实现 |
| 持久化离线补传 | 业务语义，未来作为独立扩展包 |
| 生成 mock / sim | 示例项目里手写，核心不介入 |

</td></tr>
</table>

---

## 目录

```
prism/
├── pkg/
│   ├── net/            L1 传输与分帧
│   ├── frame/          L2 命令号定位
│   ├── session/        L3 会话与配对
│   ├── interaction/    L4 交互原语
│   └── assembly/       L6 装配与配置
├── archtest/              分层与组件隔离断言（仅测试）
├── cmd/
│   ├── prism/              CLI：doctor / version
│   └── protoc-gen-prism/   代码生成器
├── scripts/install.sh      一键安装
├── example/single-service/  单服务示例（工具生成）
├── example/multi-service/   多服务示例（工具生成）
├── .github/workflows/ci.yml
└── docs/ARCHITECTURE.md
```

## 命令

```bash
prism doctor   # 环境自检，缺失项给出修复命令
prism doctor -install   # 自动补齐

make plugin    # 构建生成器
make build     # 编译框架
make test      # go test ./... -race
make arch      # 分层断言
```

## 贡献

```bash
make plugin   # 构建生成器
make test     # 全部测试（-race）
make arch     # 分层断言
```

提交前请确保 `go vet ./...` 与 `go test ./... -race` 通过。协议或配置的改动需同步 `example/` 与文档。

## 许可

MIT
