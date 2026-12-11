# 目录与文件审计

> 按 `httpproxy` 的方法：每个包看职责、变化原因、依赖、最大文件、是否可独立测试。

## 已执行

| 变更 | 说明 |
|---|---|
| `pkg/httpproxy/fileproxy.go` → `httpproxy.go` | 去掉旧 fileproxy 命名 |
| `pkg/httpproxy/fileproxy_test.go` → `httpproxy_test.go` | 测试同名 |
| `pkg/assembly/bootstrap.go` 拆分 | `bootstrap_run / peers / identity / log / reconnect / conn` |
| `internal/generate/emitter/skeleton4.go` 拆分 | 改名 `skeleton_tools.go`，按 cache/db/httpproxy/session/handler/tasks/bind/api/custom/reply 拆 |
| `cmd/prism/*v1.go` 去掉版本后缀 | `init.go` / `generate.go` / `check.go`，函数去掉 V1 |
| `emitter/bootrun.go` / `bindapi.go` | 改名 `boot_run.go` / `bind_api.go` |
| `pkg/httpproxy/oss/oss.go` 拆分 | `config.go` / `fetcher.go` / `signer.go` |
| `entry/tail.go` / `store/store.go` | 改名 `entry/reader.go` / `store/disk.go` |
| 根目录构建产物 | 删除 `httpproxy-selftest`，加入 `.gitignore` |
| `gen` → `generate` | CLI、`internal/generate`、文档同步 |
| `pkg/httpproxy/contract` | Entry / Fetcher / Store / Observer 公共契约 |
| `pkg/httpproxy/httputil` | 上游 HTTP 响应转换与 Transport |
| `pkg/httpproxy` 驱动 | 全部拆成 public 驱动包 + `origin` |
| `pkg/httpproxy` 状态事件 | `Observer.State` 已上报 |
| 生成工程门面 | `app/facade.go` |
| `pkg/session/peer.go` 拆分 | `peer_lifecycle / read / observer / write` |
| `internal/generate/ir` 拆分 | `builder / validate / helpers` |
| `internal/generate/emitter/boot.go` 拆分 | `boot / boot_bind / boot_emit / boot_entry / boot_names` |
| `cmd/prism/dochtml.go` 拆分 | `doc_html / doc_markdown` |

## 包级审计

| 包 | 职责 | 当前问题 | 优化方向 |
|---|---|---|---|
| `cmd/prism` | CLI | 文档已拆 `doc_html / doc_markdown` | 保持 |
| `internal/generate` | 构建时管线 | 测试大；pipeline/sink 可拆 | 测试按 ir/emitter 分目录 |
| `internal/generate/emitter` | 生成物发射 | 已按产物拆为 `skeleton_*.go`、`boot_*.go` | 保持 |
| `internal/generate/ir` | 契约模型 | 已拆 `builder/validate/helpers` | 保持 |
| `pkg/assembly` | 运行时组合根 | 原 `bootstrap.go` 1152 行，已拆 | 保持组合根，内部继续按构建动作拆 |
| `pkg/interaction` | 报文/管线 | 文件已多，职责清楚 | `scheduler.go` 345 行可再拆 loop/state |
| `pkg/session` | 连接/身份/配对 | 已拆 `peer_lifecycle/read/observer/write` | 保持 |
| `pkg/net` | TCP/UDP | 文件小，职责清楚 | 保持 |
| `pkg/wire` | 分帧/Codec | 文件小 | 保持 |
| `pkg/httpproxy` | 边缘代理 | `contract` / `httputil` / `origin` / 全部驱动已独立 | 保持 |
| `pkg/cache` | 内存 KV | 清楚 | 保持 |
| `pkg/db` | SQLite | `db.go` 399 行 | 可拆 open/query/migrate |
| `pkg/log` | 日志 | `sink_text.go` 360 行 | 保持 |
| `pkg/observe` | 观测 | 清楚 | 保持 |

## 结论

- **已建立** `httpproxy/contract`，`server`/`oss`/`httputil` 不再依赖 internal；
- 驱动已全部拆成 public 包；
- **最大文件收益**已通过 assembly / skeleton 拆分完成；
- 下一轮优化 `pkg/db/db.go` 与 `pkg/interaction/scheduler.go`。
