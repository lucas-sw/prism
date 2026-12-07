# 实战模式：双端协议与临时对接

> 本文件收录两个完整场景的**设计思路**，逐步操作请看 [USAGE.md](USAGE.md)。

> 面向业务开发者。命令与代码均在仓库内实测通过：`prism check` = 0、
> `go build ./...` 通过、`go test ./... -race` 通过。

---

## 场景一：一个 proto 同时生成 IoT 设备端与平台端

目标：**协议只写一次**，平台端得到 server，设备端得到 client，两端在同一份命令定义上互通。

### 1. 初始化工程

```bash
prism init iot-demo -m example.com/iot-demo
```

### 2. 建两个服务，设备端复用平台端协议

一份协议 + 两份契约（server 端与 client 端）：

```text
contracts/iot/
├── iot.proto
├── iot.server.toml     # 平台端：port = 19100
└── iot.client.toml     # 设备端：port = 19100, target = "iot-server"
```

```bash
prism gen           # 产出 internal/pb/iot/{server,client}/ + apps/{iot-server,iot-client}/
```

```text
iot-demo/
├── contracts/iot/{iot.proto, iot.server.toml, iot.client.toml}
├── internal/pb/iot/{iot.pb.go, server/, client/}     # 两份胶水，无任何 .toml
├── apps/iot-server/{app.go, controller/, service/}
├── apps/iot-client/{app.go, controller/, service/}
├── internal/{common, gen/{p,app}}
└── main.go
```

### 3. 只写一次协议

把 `contracts/iot/iot.proto` 替换为下面内容：

```proto
syntax = "proto3";
package iotcore;

message LoginReq { string client_id = 1; }
message LoginAns { bool ok = 1; }

message ReportReq { string client_id = 1; string payload = 2; }
message ReportAns { bool ok = 1; }

message CommandReq { uint32 request_id = 1; string device_id = 2; string cmd = 3; }
message CommandAns { uint32 request_id = 1; bool ok = 2; }
```

`contracts/iot/iot.server.toml` 与 `iot.client.toml`（命令方向写一次，两端自动按角色取用）：

```toml
[prism]
roles   = ["server"]
framing = "cmd16"

[[command]]                     # 设备 → 平台
group = "session"
initiator = "client"
req_cmd = 0x01
req_msg = "LoginReq"
resp_cmd = 0x81
resp_msg = "LoginAns"
bind_field = "client_id"

[[command]]                     # 设备 → 平台（请求应答）
group = "telemetry"
initiator = "client"
req_cmd = 0x10
req_msg = "ReportReq"
resp_cmd = 0x90
resp_msg = "ReportAns"

[[command]]                     # 平台 → 设备（服务端发起）
group = "remote_cmd"
initiator = "server"
req_cmd = 0x12
req_msg = "CommandReq"
resp_cmd = 0x92
resp_msg = "CommandAns"
seq_field = "request_id"
```

> `roles` 只声明「基础协议以哪一侧生成」；`--proto` 派生服务会自动生成对侧角色，
> 命令方向由 `initiator` 决定，两端天然一致。

### 4. 生成

```bash
prism gen
```

产物：

| 位置 | 内容 |
| --- | --- |
| `internal/pb/iot/server/` | `ServerService`（平台端出站 + 入站注册） |
| `internal/pb/iot/client/` | `ClientService`（设备端出站 + 入站注册），并重导出消息类型 |
| `apps/{iot-server,iot-client}/` | 四层目录（controller 生成 / service 业务） |
| `apps/<app>/apps/<app>/internal/gen/p + bootstrap` | 全局门面与装配层（100% 机生） |

设备端业务 import 自己的角色子包即可：

```go
// internal/pb/iot/client/ 内自动生成
type LoginReq = iotpb.LoginReq   // 消息类型重导出
```

### 5. 平台端业务（server）

```go
// apps/iot-server/controller/session/controller.go（生成物：注册入站）
func New(out iotpb.ServerService) *Controller {
	c := &Controller{Out: out}
	out.RegisterSessionHandler(c)
	out.RegisterTelemetryHandler(c)
	return c
}

// 设备上报：落库/缓存后回执；可继续调用 p.SvcXxx 或其他服务
func (c *Controller) ReportReq(ctx *interaction.Context, req *iotpb.ReportReq) (*iotpb.ReportAns, error) {
	p.Log.Info("上报", "device", req.GetClientId(), "payload", req.GetPayload())
	return &iotpb.ReportAns{Ok: true}, nil
}
```

平台主动下发到设备（server 端按身份寻址）：

```go
_, err := c.Out.To("iot-edge-001").RemoteCmd().
	CommandReq(ctx, &iotpb.CommandReq{RequestId: 1, DeviceId: "iot-edge-001", Cmd: "reboot"})
```

### 6. 设备端业务（client）

```go
// apps/iot-client/app.go：拨号完成后启动登录循环
func (s *Service) OnStart(ctx context.Context) error { return s.Controller.Start(ctx) }

// apps/iot-client/controller/controller.go
func (c *Controller) Start(ctx context.Context) error {
	go func() {
		for {
			if _, err := c.Out.Session().LoginReq(ctx, &iotclientpb.LoginReq{ClientId: "iot-edge-001"}); err == nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
	}()
	return nil
}
```

设备上报：

```go
_, err := c.Out.Telemetry().ReportReq(ctx, &iotclientpb.ReportReq{ClientId: "iot-edge-001", Payload: `{"temp":21.5}`})
```

### 7. 跑起来 / 端到端测试

```bash
go run .                                  # 同一进程：平台端监听、设备端拨号
go test ./... -race
```

端到端测试要点（真实 TCP，非 mock）：

```go
ready := make(chan struct{})
errCh := make(chan error, 1)
go func() {
	errCh <- app.Run(ctx, app.WithConfigPath("prism.toml"),
		app.WithOnReady(func() { close(ready) }))
}()
select {
case <-ready:                                    // 就绪后再读 p 全局句柄，无数据竞争
case err := <-errCh:
	t.Fatalf("app.Run failed: %v", err)
}
```

> `WithOnReady` 在「全部服务构建完毕、server 已监听、client 已开始拨号」后回调一次，
> 是测试安全读取 `p.Svc<Name>` 的同步点。

### 8. 验收

```bash
prism check          # 单向 DAG / 隔离红线，退出码 0
rm -rf internal/gen && prism gen   # 机生装配层可无损重建
go test ./... -race
```

---

## 场景二：临时对接 X、Y 两个外部服务

典型场景：`iot-core` 需要临时读取 X（设备档案 `warehouse`）并给 Y（工单 `ticket`）建单，
三个月后要下线。要求：**核心业务不直接依赖它们的实现，可随时删除。**

### 1. 把 X / Y 作为独立服务接入（若已存在可跳过）

```bash
mkdir -p contracts/warehouse contracts/ticket
# 各自写 <group>.proto 与 <group>.server.toml（port 分别 19800 / 19801）
prism gen
```

各自声明跨服契约（`apps/<svc>/api/api.go`）：

```go
// apps/warehouse/api/api.go —— X 系统
package api

type API interface {
	DeviceModel(deviceID string) (string, error)
}
```

```go
// apps/ticket/api/api.go —— Y 系统
package api

import "context"

type API interface {
	OpenTicket(ctx context.Context, deviceID, reason string) (string, error)
}
```

由各自 `controller` 实现（与 `p.SvcWarehouse.API` 同一接口，编译期强校验）。

### 2. 在业务服务内建「临时对接层」

目录：`apps/iot-server/service/integration/integration.go`

```go
// Package integration 是临时对接层：X/Y 收敛成两个小接口，随时可删。
package integration

import (
	"context"

	"example.com/iot-demo/apps/<app>/internal/gen/p"
)

type XClient interface {
	DeviceModel(deviceID string) (string, error)
}

type YClient interface {
	OpenTicket(ctx context.Context, deviceID, reason string) (string, error)
}

type Clients struct {
	X XClient
	Y YClient
}

// New 从 p 门面取默认实现；服务未启用时字段为 nil，业务判空即可降级。
func New() Clients {
	c := Clients{}
	if p.SvcWarehouse != nil && p.SvcWarehouse.API != nil {
		c.X = p.SvcWarehouse.API
	}
	if p.SvcTicket != nil && p.SvcTicket.API != nil {
		c.Y = p.SvcTicket.API
	}
	return c
}

func (c Clients) DeviceContext(ctx context.Context, deviceID string) (model, ticket string) {
	if c.X != nil {
		model, _ = c.X.DeviceModel(deviceID)
	}
	if c.Y != nil {
		ticket, _ = c.Y.OpenTicket(ctx, deviceID, "临时对接")
	}
	return model, ticket
}
```

### 3. 装配与调用

```go
// apps/iot-server/app.go —— 只多一行注入
func New(out iotpb.ServerService) *Service {
	return &Service{Out: out, Controller: controller.New(out, integration.New())}
}
```

```go
// apps/iot-server/controller/controller.go —— 业务只依赖本服抽象
type Controller struct {
	Out  iotpb.ServerService
	Deps integration.Clients
}

func (c *Controller) LoginReq(ctx *interaction.Context, req *iotpb.LoginReq) (*iotpb.LoginAns, error) {
	model, ticket := c.Deps.DeviceContext(ctx.Ctx(), req.GetClientId())
	p.Log.Info("临时对接", "model", model, "ticket", ticket)
	return &iotpb.LoginAns{Ok: true}, nil
}
```

红线检查（`prism check` 强制）：

| 允许 | 禁止 |
| --- | --- |
| `apps/iot-server` → `apps/warehouse/api`、`apps/ticket/api` | `apps/iot-server` → `apps/warehouse`（业务包） |
| 业务 → `apps/<app>/internal/gen/p`、`internal/common` | 业务 → `apps/<app>/internal/bootstrap` |

### 4. 下线清单（三个月后）

```bash
# 1) 删除临时对接层与注入
rm -rf apps/iot-server/service/integration
# 2) 去掉 app.go 的 integration.New() 与 controller 的 Deps 字段/调用
# 3) 删除 X/Y 服务（gen 不会自动删代码，只告警）
rm -rf apps/warehouse apps/ticket
#    并从 prism.toml 删除 [services.warehouse] / [services.ticket]
# 4) 重新生成并验收
prism gen && prism check && go build ./... && go test ./... -race
```

### 5. 若 X / Y 不是 Prism 服务（HTTP / SDK）

保持同样的边界：在 `service/integration` 里定义接口 + HTTP 适配器，
实现放在本服私有包中，核心业务只依赖接口。`apps/<svc>/proto` 与 `apps/<svc>/api`
仍然禁止依赖 `internal/*` 与外部业务包，保证通信层不被污染。

---

## 附：隔离规则速查（`prism check`）

| # | 层 | 允许 | 禁止 |
| --- | --- | --- | --- |
| 1 | `internal/common` | 标准库 | `apps/*`、`internal/gen/*` |
| 2 | `apps/<svc>/proto` | 标准库、protobuf、`pkg/*`、其他 `apps/*/proto` | `internal/*`、`apps/*` 业务包 |
| 3 | `apps/<svc>/api` | 标准库、`internal/common`、`apps/*/proto` | `internal/gen/*`、`apps/*` 业务包 |
| 4 | `apps/<svc>/**` | `internal/common`、`apps/<app>/internal/gen/p`、他服 `proto`/`api` | `apps/<app>/internal/bootstrap`、他服业务包 |
| 5 | `apps/<app>/internal/gen/p` | `apps/*/proto`、`apps/*/api` | `apps/<app>/internal/bootstrap`、`apps/*` 业务包 |

> 规则 2 允许引用其他 `apps/*/proto`，用于「同一 proto 派生对侧角色」的角色专属胶水。
