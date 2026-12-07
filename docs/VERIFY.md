# 验收流程

> **每次改动后必须跑通。** `make verify` 一条命令覆盖小白流程、功能修改、
> 架构演进与 example 同步四大类检查。

## 为什么需要它

框架的改动容易只验证「自己改的那块」，而漏掉：

- 新用户能否按提示从零跑通
- 改 proto 后生成物是否仍可编译
- 新增协议后架构是否仍自洽
- example 是否落后于当前生成器

`scripts/verify.sh` 把四类检查固化成可重复执行的脚本，任一环节失败即非零退出。

## 使用

```bash
make verify          # 完整验收（含 example，约 1-2 分钟）
make verify-fast     # 本地快速迭代（跳过 example，约 30 秒）
```

或直接调用：

```bash
./scripts/verify.sh
./scripts/verify.sh --fast
```

## 检查项

### ① 仓库自身

| 检查 | 说明 |
| --- | --- |
| `go build ./...` | 全仓编译 |
| `go vet ./...` | 静态检查 |
| `gofmt` | 无未格式化文件 |

### ② 单元测试与架构

| 检查 | 说明 |
| --- | --- |
| `go test ./... -race` | 全量测试，竞态检测 |
| `archtest` | L1–L7 分层与隔离断言 |

### ③ 工具链

| 检查 | 说明 |
| --- | --- |
| `make cli` | 构建单二进制 `prism`（生成器内置） |
| 旧插件检测 | PATH 里残留 `protoc-gen-prism` 只提示，不影响生成 |

> `prism gen` 已改为进程内调用生成器，不再依赖任何外部插件；
> 残留的旧 `protoc-gen-prism` 可以安全删除。

### ④ 小白流程（configs 布局）

模拟一个新用户，只照 `prism init` 的提示操作：

```bash
prism init verify -m example.com/verify
cd verify
# 写 contracts/group/{group.proto, group.server.toml, group.client.toml}
prism config check
prism gen
go build ./...
```

并校验产物结构：

- `internal/pb/<group>/server/<group>_prism.go` 存在
- `internal/pb/<group>/client/<group>_prism.go` 存在
- `apps/<group>-server/controller/<group>/` 存在
- `apps/<group>-client/service/<group>/` 存在

### ⑤ 功能修改

| 步骤 | 验证点 |
| --- | --- |
| proto 新增字段 | `gen` 后 controller 转发参数随之更新 |
| 新增命令（两端同步） | `gen` 后两端都有对应 handler |
| 改 business 后重新 gen | 仍可编译 |

### ⑥ 架构演进

| 步骤 | 验证点 |
| --- | --- |
| 新增第二个协议 `contracts/stat/` | `config check` 通过 |
| | `gen` 产出 `internal/pb/stat/{server,client}/` |
| | 新服务目录 `apps/stat-server/` 出现 |
| | 全仓仍可编译 |

### ⑦ 生成幂等性

连续两次 `prism gen`，`internal/pb/`、`apps/`、`internal/` 下全部文件的 md5 必须一致。

### ⑧ Example 同步

对每个 `example/*/`：

1. `prism gen` → `go build` → `prism check` 必须通过
2. 生成后**不能有 diff**（有 diff 说明 example 落后于当前生成器）

> **例外**：`*.pb.go` 由 `protoc-gen-go` 生成，其内容随插件版本变化
> （v1.28 与 v1.36 生成的结构不同）。这类差异不计为 example 落后，
> 脚本会单独提示当前本机版本。

## 失败排查

### 生成报出与 configs 不一致的旧错误

`prism gen` 不再调用外部插件，但 PATH 里如果残留旧版 `protoc-gen-prism`，
verify 会给出提示。确认并清理：

```bash
command -v protoc-gen-prism   # 若指向 ~/go/bin，可删除
rm "$(go env GOPATH)/bin/protoc-gen-prism"
```

### example 产生 diff

```bash
make verify
# 查看具体差异
git diff --stat -- example/

# 确认差异合理后提交
git add example/ && git commit -m "example: 同步生成产物"
```

### `go build` 在验收工程里失败

脚本用本地 `replace` 指向仓库源码，不依赖远端 tag。若失败且提示找不到模块，
先确认 `go env GOPROXY` 可用（拉取 protobuf/toml 等第三方依赖）。

## 发版前

`docs/RELEASE.md` 的验收步骤与本脚本一致，可直接：

```bash
make verify
```

全部通过后再打 tag。
