<div align="center">

<img src="docs/logo.png" width="88" height="88" alt="Prism">

# Prism

**声明式 Protobuf 双端协议框架：一份 `.proto` + 一份 TOML 契约，生成双端协议胶水与可运行工程。**

[![Go](https://img.shields.io/badge/go-1.21%2B-00ADD8)](https://go.dev)
[![License](https://img.shields.io/github/license/lucas-sw/prism)](LICENSE)

[使用手册](docs/USAGE.md)

</div>

---

## 快速开始

```bash
prism init demo && cd demo
prism gen
go run .
```

**应该看到**双端在同一进程内跑通：

```json
{"msg":"listen","addr":"127.0.0.1:19700","role":"server"}
{"msg":"dial","addr":"127.0.0.1:19700","role":"client","client_id":"echo_client-001"}
{"msg":"reply","resp":"{\"seq\":1796659841,\"msg\":\"ping@00:10:41\"}"}
```

## 核心概念

| 概念 | 说明 |
|---|---|
| **1 个 TOML = 1 个服务** | 含 `listen` 或 `dial` 的契约即一个服务；不含端点的 `.spec.toml` 供 `use` 复用 |
| **三种线格式** | `cmd16` / `cmd32` / `envelope(Packet+oneof)`，切一行 `codec` 即可 |
| **目录约定** | `proto/`（手写）→ `gen/`（生成）→ `services/`（手写） |
| **零循环依赖** | `services/A` 禁止 import `services/B`，跨服务只经 `gen/p` 的 `p.<Service>` |

## 工程结构

```text
proto/<group>/           *.proto + *.{server,client}.toml + 可选 *.spec.toml
gen/pb/                  消息代码、命令号常量、NewMessage
gen/p/                   p.Log / p.Cache / p.DB / p.<Service>
gen/boot/<service>/      编解码装配、路由分发、启停编排
services/<service>/      handler.go / api.go / logic.go / store.go（gen 不覆盖）
main.go                  入口
```

## CLI

```bash
prism init [dir] [-m <module>]   # 初始化可运行工程
prism gen                        # 生成 gen/，补 services/ 骨架
prism check                      # 契约校验 + 领域隔离
prism doctor                     # 工具链自检
prism doc web                    # 离线文档 http://127.0.0.1:8099
```

## 开发

```bash
make cli          # 构建 .bin/prism
go test ./...     # 全量测试
make arch         # 分层架构断言
```

## 许可

[MIT](LICENSE) © 2026 lucas-sw
