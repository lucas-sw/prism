# multi-service：5 服务实战验证

工程目录、协议胶水、全局装配**全部由 `prism` CLI 生成**；只有业务逻辑写在
`apps/<svc>/app.go`（工具首次生成骨架，之后不再覆盖）。

## 拓扑（Django 垂直切片）

```
apps/
├── ceis/        server + cache   设备接入：上报落缓存、转发主云、监控记账
├── ogcp/        client           主云连接
├── ogcp_backup/ client（派生）    备云连接，复用 apps/ogcp/proto
├── monitor/     server + cache   事件计数与查询
└── device/      client           模拟设备：登录、周期上报、响应指令
internal/
├── app/run.go   全局装配（100% 生成）
└── p/           prism.go 生成 + api.go 跨服接口
```

## 命令

```bash
make gen     # 生成 apps/*/proto 胶水、internal/p、internal/app
make build
make check   # 隔离红线
make test    # 端到端（真实 TCP，-race）
make regen   # 二次生成幂等校验
```

## 端到端用例

1. **主链路**：上报 → ceis 缓存 → ogcp 转发主云 → monitor 计数；
   主云控制 → ogcp → ceis → device 全链路。
2. **冷启动断网自愈**：备云不启动时 `ogcp_backup` 首次拨号失败不致命，
   延迟拉起备云后在重连周期内自动恢复。
3. **端口冲突致命退出**：ceis 端口被占用时 `app.Run` 迅速返回错误。

全部用例 `-race` 通过，总耗时 < 2s。
