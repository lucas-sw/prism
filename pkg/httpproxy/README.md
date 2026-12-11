# pkg/httpproxy

轻量边缘文件代理：worker 从上游拉取文件到本地 `.part`，客户端可**同时在下载**
（边下边传），同一 key 只回源一次；失败重试 3 次后所有客户端一起失败。

## 配置

最小配置只有三项：

```go
p, err := httpproxy.New(httpproxy.Config{
    CacheDir: "/data/fw",   // 必填
    MaxSize:  50 << 30,     // 0 = 不限
    Upstream: httpproxy.Upstream{Driver: "oss", OSS: httpproxy.OSS{
        Endpoint: "oss-cn-hangzhou.aliyuncs.com",
        Bucket:   "firmware",
        AccessKey: os.Getenv("OSS_AK"),
        SecretKey: os.Getenv("OSS_SK"),
        Prefix:   "ota/",
    }},
})
http.Handle("/f/", p.Handler())
```

## 上游驱动

| Driver | 云 | 签名 | 关键字段 |
|---|---|---|---|
| `""` / `http` | 默认：直接 HTTP 源站 | 无 | `HTTP.Base` |
| `url` | 任意完整 URL 模板 | 无 | `URL.Template`（含 `{key}` 或固定地址） |
| `file` / `usb` | 本地目录 / U 盘 | 无 | `File.Root`（挂载目录） |
| `oss` | 阿里云 OSS | V1 查询串签名 | `Endpoint/Bucket/AccessKey/SecretKey/Prefix` |
| `cos` | 腾讯云 COS | `q-sign-algorithm=sha1` | `Bucket/Region/SecretID/SecretKey/Prefix` |
| `obs` | 华为云 OBS | S3 V2 查询串签名 | `Endpoint/Bucket/AccessKey/SecretKey/Prefix` |
| `kodo` | 七牛云 Kodo | 私有下载 URL | `Domain/AccessKey/SecretKey/Prefix` |
| `s3` | AWS / MinIO 等 | SigV4 预签名 | `Endpoint/Bucket/Region/AccessKey/SecretKey/PathStyle` |

`file` 驱动把 U 盘文件复制进本地缓存：落盘完成后源盘可拔掉，后续请求由缓存提供。

所有云驱动共享默认值：`UseSSL=true`、`Expires=10m`、`DialTimeout=10s`、`ReadTimeout=60s`。

TLS 只用于 **worker → 上游**；客户端侧（`/f/<key>`）是纯 HTTP，无 TLS 配置。

## 端点

| 路径 | 说明 |
|---|---|
| `GET /f/<key>` | 下载；支持 `Range`、`HEAD`、`ETag` |
| `GET /status` | 运行统计（`Requests` / `Fetches` / `Failed` / `BytesSent` / 缓存体积） |
| `GET /files` | 只读文件列表页（USB + 已缓存），`WebUI=true` 时启用 |
| `GET /api/files` | 同上，JSON 格式 |
| `GET /proxy?url=` | 网页/文件下载代理，`WebProxy=true` 时启用；默认拒绝内网地址 |
| `POST /api/upload` | 上传文件到 `UploadDir`（multipart：`file`/`key`/`token`），`UploadToken` 非空时启用 |

## 失败语义

- 每次回源最多尝试 **3 次**（续传 + 指数退避）
- 3 次都失败 → 所有等待中的客户端一起失败（未发头 502；已发头断开连接）
- 失败后冷却 30s，期间新请求返回 `503 + Retry-After`；冷却结束自动续传

## 观测

实现 `httpproxy.Observer` 注入即可接入自己的日志/指标：

```go
type Observer interface {
    Request(RequestEvent)
    Fetch(FetchEvent)
    State(StateEvent)
}
```

## 包布局

```text
pkg/httpproxy/
├── contract/            公共契约：Entry / Fetcher / Store / Observer
├── httputil/            公共 HTTP 工具：BuildObject / NewTransport
├── origin/              云驱动公共配置与签名工具
├── server/              HTTP 层：/f/<key>、Range、HEAD、/proxy、/files、上传
├── oss/                 阿里云 OSS 驱动
├── cos/                 腾讯云 COS 驱动
├── obs/                 华为云 OBS 驱动
├── kodo/                七牛云 Kodo 驱动
├── s3/                  S3 兼容驱动
├── httporigin/          明文 HTTP 源站
├── urlorigin/           URL 模板
├── fileorigin/          本地目录 / U 盘
├── internal/bus/        key → Entry，单 worker 编排
├── internal/entry/      .part 状态与 tailReader
├── internal/worker/     回源、重试、commit
├── internal/store/      .part / .bin / .meta
├── internal/observe/    Counter 实现
└── httpproxy.go        公共门面：Config / New / Handler / Stats
```

`server` 不 import 驱动，驱动不 import `server`；所有 public 子包只依赖
`contract` / `httputil` / `origin`，不依赖 `internal`。
