# iot-gateway：IoT 网关业务项目

按 Prism 规范构建的多服务二进制协议项目：**目录结构、协议胶水、全局装配全部由
`prism` 工具生成**，业务逻辑只写在 `apps/<svc>/app.go`（工具首次生成骨架，之后不覆盖）。

## 服务拓扑

| 服务 | 角色 | 地址 | 缓存 | 协议消息 |
| --- | --- | --- | --- | --- |
| `gateway` | server | 监听 `:19500` | ✅ | 登录 `0x01`、上报 `0x10`、单向遥测 `0x11`(no_reply)、下发 `0x12` |
| `cloud` | client | 拨号 `:19600` | — | 登录 `0x01`、转发 `0x20`、控制 `0x21` |
| `cloud_backup` | client（派生自 `cloud`） | 拨号 `:19601` | — | 复用 `apps/cloud/proto` |
| `metrics` | server | 监听 `:19700` | ✅ | 登录 `0x01`、查询 `0x30` |

## 核心链路

```
设备 ──ReportReq(0x10)──▶ gateway ──ForwardReq(0x20)──▶ cloud ──▶ 云
                          │  ├─ 写 p.SvcGateway.Cache: report:<dev> / reports:<dev>
                          │  └─ p.SvcMetrics.API.RecordEvent("gateway")
设备 ──NotifyReq(0x11, no_reply)──▶ gateway（单向，仅落缓存 + 记账）
云 ──ControlReq(0x21)──▶ cloud ──p.SvcGateway.API.SendToDevice──▶ gateway ──CommandReq(0x12)──▶ 设备
metrics ──QueryReq(0x30)──▶ 读 p.SvcGateway.Cache（设备数）+ 自身事件计数
```

跨服协作统一走 `p` 门面：

| 方式 | 调用 |
| --- | --- |
| 跨服发协议包 | `p.SvcCloud.Out.Telemetry().ForwardReq(...)` |
| 跨服读写缓存 | `p.SvcGateway.Cache`（`gateway` 在 `prism.toml` 开启 cache） |
| 跨服业务方法 | `p.SvcGateway.API.SendToDevice(...)`、`p.SvcMetrics.API.RecordEvent(...)` |

## 命令

```bash
make gen     # prism gen：协议胶水 + internal/p/prism.go + internal/app/run.go
make build   # go build ./...
make vet     # go vet ./...
make check   # prism check：单向 DAG 与隔离红线
make test    # go test ./... -v -race（真实 TCP 端到端）
make regen   # 二次生成零 diff 校验
```

## 端到端验收（`e2e_test.go`，真实 TCP，禁止 mock 绕过）

| 用例 | 覆盖 |
| --- | --- |
| `TestGatewayEndToEnd` | 主链路真实收发：设备登录 / ReportReq 请求应答 / NotifyReq 单向推送 / 云端控制下发 / 跨服缓存与 API / metrics 真实建连查询 / 主备云实例隔离 |
| `TestColdStartBackupSelfHeals` | 备云冷启动断网：`cloud_backup` 首次拨号失败不退出，延迟拉起后自动重连 |
| `TestGatewayPortConflictFatal` | gateway 监听端口被占用：`app.Run` 返回非 nil 错误并干净退出 |

## 目录

```text
iot-gateway/
├── main.go                 # app.MustRun(ctx)
├── prism.toml              # 拓扑 / 端口 / 重连 / 缓存 / 日志
├── e2e_test.go             # 真实 TCP 端到端验收
├── apps/
│   ├── gateway/{proto/, app.go}
│   ├── cloud/{proto/, app.go}
│   ├── cloud_backup/app.go # 无 proto/，复用 apps/cloud/proto
│   └── metrics/{proto/, app.go}
└── internal/
    ├── app/run.go          # [生成] 装配、启停时序、优雅退出
    └── p/{prism.go(生成), api.go(跨服接口总览)}
```
