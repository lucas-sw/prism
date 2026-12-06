# single-service：单服务示例

最小可用 Prism 工程：一个 `echo` 服务（登录 + 回显）。
**目录结构、协议胶水与 `internal/gen` 全部由 `prism` 工具生成**，
业务逻辑只写在 `apps/echo/controller/`。

## 结构

```
single-service/
├── main.go                 app.MustRun(ctx)
├── prism.toml              端口与日志
├── apps/echo/
│   ├── app.go              极薄装配壳
│   ├── proto/              echo.proto + echo.toml + 生成胶水
│   └── controller/         入站处理：login / echo
├── internal/
│   ├── common/             consts / vars / errors / utils
│   └── gen/                p 门面 + app 装配（100% 机生）
└── e2e_test.go             真实 TCP 登录 + 回显
```

## 命令

```bash
make gen     # 生成协议胶水 + internal/gen
make build
make check   # 单向 DAG 红线
make test    # 真实 TCP 端到端（-race）
make regen   # 二次生成零 diff
```
