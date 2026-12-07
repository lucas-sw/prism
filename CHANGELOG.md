# 更新日志

本项目遵循 [语义化版本](https://semver.org/lang/zh-CN/)。
模块路径 `github.com/lucas-sw/prism`，托管于内网 GitLab。

## [v0.1.0] - 2026-12-07

首个发布版本。包含完整的「声明式协议 → 代码生成 → 单进程多服务装配」链路。

### 新增

**CLI 命令**

- `prism init` / `prism add` / `prism gen` / `prism check` / `prism doctor` 基础命令
- `prism proxy`：指定 prism 自身模块来源（本地目录 / 模块代理）
  - 默认走 GitHub，内网可指向本地源码，`init` 自动写入 `replace`
- `prism doc web`：内置文档服务，文档通过 `go:embed` 打包进二进制
  - `prism doc export <目录>` 导出静态站点
  - 自带极简 Markdown 渲染，零第三方依赖
  - 路由：`/` 首页、`/doc/<file>.md` 渲染页、`/raw/<file>.md` 原文

**生成器**

- 按 group 生成四层目录：
  - `controller/<group>/` —— 协议入口与参数适配（生成器所有）
  - `service/<group>/` —— 业务实现（用户所有，仅首次生成）
  - `api.go` —— 对外接口，暴露各分组的 `Service`
  - `app_gen.go` —— 机械装配与路由注册
- 同一份 `.proto` 可被多个服务复用（`prism add --proto` 派生对端角色）
- 生成产物带 marker，手写文件拒绝覆盖；内容一致则跳过（保留 mtime）

**运行期**

- 单进程启动 N 个服务：先同步启动全部 server，再并发启动 client
- 请求应答配对（可选 `seq_field` 并发配对）、单向发送、周期任务
- 连接身份绑定（`bind_field`），断连自动解绑并触发 `OnOffline`
- 客户端断线退避重连
- 可选基础设施：`pkg/cache`（分片 TTL 缓存）、`pkg/db`（SQLite 主备双池）

**文档**

- `docs/USAGE.md`：主文档，0.Quickstart / 1.简介 / 2.关键字含义 / 3.Usage
- `docs/PARADIGM.md`：工程范式（N 服务单进程装配、四层职责、增量规则）
- `docs/LAYOUT.md`：逐文件清单与所有权速查
- `docs/ARCHITECTURE.md`、`docs/CLI.md`、`docs/INSTALL.md`、`docs/PATTERNS.md`

### 校验

生成期会拒绝以下情况（错误统一为 `[<layer>:<reason>] <detail> -> Hint: <fix>` 格式）：

- 未知 TOML 键（带拼写建议）
- `group` 不在白名单（`session` / `telemetry` / `order` / `remote_cmd`）
- 命令号超过 `0xFF`、命令号或消息名重复
- `no_reply` 命令又声明了应答
- 协议不是 proto3
- server 端没有 `bind_field`，或声明的 `bind_field` 多于一条
- `periodic` 命令的 `initiator` 不是 `client`
- `seq_field` / `bind_field` 字段类型不符

运行期校验：

- `client` 角色缺少 `client_id` 时启动即报错

### 已知限制

- 只支持 proto3（proto2 的标量指针语义与生成代码不兼容）
- 只支持 `cmd16` 分帧（命令号 1 字节，单协议最多 256 条命令）
- `group` 为固定白名单，不可自定义
- 修改协议后 `service/<group>/` 中的旧方法不会自动清理，需按编译错误手工处理
- 示例工程的 `.pb.go` 由不同版本的 `protoc-gen-go` 重新生成会产生格式差异（属正常）
