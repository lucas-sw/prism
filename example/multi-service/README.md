# multi-service：多服务示例（Django 垂直切片）

3 个物理隔离服务，展示重/轻服务两种形态、跨服契约与故障自愈。
**结构、协议胶水与 `internal/gen` 全部由 `prism` 工具生成**。

## 服务

| 服务 | 角色 | 形态 | 职责 |
| --- | --- | --- | --- |
| `ceis` | server + cache | 重服务：`api/` + `controller/`(多文件) + `service/telemetry/` + `utils/` | 设备接入：上报落缓存、转发云端、跨服下发 |
| `ogcp` | client | 轻服务：`app.go` + `proto/` + `controller/` | 云连接：转发上报、接收控制 |
| `ogcp_backup` | client（派生） | 仅 `app.go` + `controller/` | 备云连接，独立连接与状态 |

## 跨服协作

```
设备 ─ReportReq─▶ ceis ─p.SvcOgcp.Out─▶ 云端
云 ─ControlReq─▶ ogcp ─p.SvcCeis.API.SendToDevice─▶ ceis ─CommandReq─▶ 设备
ceis 上报写入 p.SvcCeis.Cache；ogcp 经 p.SvcCeis.API 读缓存/下发
```

- 跨服契约：`apps/ceis/api/api.go` 的 `type API interface`，由 ceis controller 实现；
- `prism gen` 自动在句柄生成 `API` 字段并注入 `inst.Controller`，未声明的服务零空壳；
- 派生实例在 `prism.toml` 用 `proto = "ogcp"` 声明，无自己的 `proto/`。

## 命令

```bash
make gen     # 生成协议胶水 + internal/gen
make check   # 5 条隔离红线
make test    # 3 个端到端用例（-race，< 2s）
make regen   # 二次生成零 diff
```

端到端用例：主链路（上报/单向遥测/转发/云端控制下发）、
**备云冷启动断网自愈**、**ceis 端口冲突致命退出**、**优雅退出**。
