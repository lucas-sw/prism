# multi-service：5 服务实战验证

用 `prism` CLI 从零生成的多服务工程，验证「目录即服务」架构的全部核心能力。

## 拓扑

| 服务 | 角色 | 协议 | 端口 | 职责 |
| --- | --- | --- | --- | --- |
| `ceis` | server + cache | ceis | 19100 | 设备接入：上报落缓存、转发主云、监控记账 |
| `ogcp` | client | ogcp | → 19200 | 主云连接：转发上报、接收控制 |
| `ogcp_backup` | client（派生） | ogcp | → 19201 | 备云连接：同协议独立实例 |
| `monitor` | server + cache | monitor | 19300 | 事件计数与查询 |
| `device` | client | device | → 19100 | 模拟设备：登录、周期上报、响应指令 |

`ogcp_backup` 通过 `prism.toml` 中 `[services.ogcp_backup] proto = "ogcp"` 派生，复用同一份协议定义。

## 命令

```bash
make gen     # 生成 internal/api、p、app、service
make build
make check   # 5 条隔离红线
make test    # 端到端测试（真实 TCP，-race）
make run     # 直接运行全部 5 个服务
```

端到端测试会真实启动两个 TCP 云端点（主云 19200 / 备云 19201），验证：

1. 5 个服务同时上线，客户端身份互不串包；
2. device 上报 → ceis 缓存 → 经 ogcp 转发主云 → monitor 计数；
3. 主云下发控制 → ogcp → ceis → device 全链路；
4. 备云下线（故障隔离）后主链路继续工作；
5. 收到取消信号后优雅退出，`app.Run` 返回 nil。

## 跨服访问

```go
p.SvcCeis.Cache.Set("dev:"+id, payload)       // 服务自己的缓存
p.SvcOgcp.Out.Telemetry().ForwardReq(ctx, ..) // 其他服务的出站
p.SvcMonitor.API.RecordEvent("ceis")          // 其他服务的业务 API
p.SvcCeis.API.SendToDevice(ctx, dev, "reboot")
```
