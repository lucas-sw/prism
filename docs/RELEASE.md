# 发布流程

> 本文说明如何把 prism 打成一个可被 `go install` / `go get` 消费的版本。

## 版本号从哪来

**不需要手改版本常量。** 版本在构建时由 `-ldflags -X` 注入：

| 来源 | 取值 |
| --- | --- |
| `make cli` / `make plugin` | `git describe --tags --always --dirty` |
| `go install ...@v0.0.3` | 无 ldflags，回退到 `cmd/prism/main.go` 里的 `version` 默认值 |

查看效果：

```bash
make cli
.bin/prism version
```

```
prism v0.0.1
  commit  47150cf
  built   2026-12-07T06:02:47Z
```

工作区有未提交改动时会带 `-dirty` 后缀：

```
prism v0.0.1-dirty
```

## 版本号的三种形态

| git 状态 | 注入值 | 说明 |
| --- | --- | --- |
| 有 tag、工作区干净 | `v0.0.1` | 正式发布形态 |
| 有 tag、有未提交改动 | `v0.0.1-dirty` | 提示构建不纯净 |
| 无 tag | `a1b2c3d`（短 commit） | 开发中 |

## 发版步骤

### 1. 验收

```bash
cd ~/workspace/prism

make build          # 编译
go vet ./...        # 静态检查
make test           # 单测（含 -race）
make arch           # 架构断言

# 示例工程
for ex in example/single-service example/multi-service; do
  ( cd "$ex" && make build && make check )
done
```

**全部通过才能继续。**

### 2. 更新 CHANGELOG

在 `CHANGELOG.md` 顶部加入新版本段落：

```markdown
## [v0.0.3] - 2026-12-07

### 新增
- ...

### 修复
- ...

### 破坏性变更
- ...
```

版本号规则（[语义化版本](https://semver.org/lang/zh-CN/)）：

| 变更类型 | 版本位 | 示例 |
| --- | --- | --- |
| 破坏性变更 | MAJOR | `v1.0.0` |
| 向后兼容的新功能 | MINOR | `v0.0.3` |
| 向后兼容的修复 | PATCH | `v0.0.3` |

> **注意**：`v0.0.01` 这类带前导零的写法会被 Go 工具链拒绝
> （`version "v0.0.01" invalid: must be of the form v1.2.3`），必须用 `v0.0.1`。

### 3. 同步默认版本常量

`go install` 无法传 ldflags，会用到 `cmd/prism/main.go` 里的默认值，**这里要手动同步**：

```go
var (
	version = "0.1.0"   // ← 改成与 tag 一致（不带 v 前缀）
	commit    = ""
	buildTime = ""
)
```

### 4. 提交并推送

```bash
git add -A
git commit -m "release: v0.0.3"
git push origin main
```

### 5. 打 tag 并推送

```bash
git tag -a v0.0.3 -m "prism v0.0.3

主要变更：
- ...

详见 CHANGELOG.md"

git push origin v0.0.3
```

> **必须推送 tag**，只推 `main` 不会让 `go install @v0.0.3` 生效。

### 6. 验证发布

```bash
# 在一个干净环境安装（避免用到本地缓存）
GOMODCACHE=$(mktemp -d) GOPATH=$(mktemp -d) \
  go install github.com/lucas-sw/prism/cmd/prism@v0.0.3

# 确认版本
$(go env GOPATH)/bin/prism version
```

**应该看到**与 tag 一致的版本号。

再验证生成能力：

```bash
rm -rf /tmp/reltest && mkdir /tmp/reltest && cd /tmp/reltest
prism init example.com/reltest
prism add echo --role=server --addr=127.0.0.1:19700
prism gen
go get github.com/lucas-sw/prism@v0.0.3
go build ./...
```

## 撤销一次发布

```bash
# 删除远端 tag
git push origin --delete v0.0.3

# 删除本地 tag
git tag -d v0.0.3
```

> 如果已经有人 `go get` 过该版本，Go 的模块代理可能已缓存，撤销后需要换新版本号。

## 常见问题

### `go install @v0.0.3` 报 `unknown revision`

tag 没推送到远端：

```bash
git ls-remote --tags origin | grep v0.0.3
```

没有输出说明未推送，执行 `git push origin v0.0.3`。

### 安装后版本号是旧的

`go install` 用了模块缓存里的旧产物。清缓存重试：

```bash
go clean -modcache && go install github.com/lucas-sw/prism/cmd/prism@v0.0.3
```

### `make cli` 构建出的版本带 `-dirty`

工作区有未提交改动，属正常提示。发布前确保 `git status` 干净。

### 内网无法直接 `go install`

模块路径 `github.com/lucas-sw/prism` 与实际托管地址不一致，需配置 `insteadOf`，
见 README 的「用 `go install` 安装（GitLab 源）」备注。
