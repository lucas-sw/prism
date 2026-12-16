# pkg/httpproxy

设备请求 `/f/<key>` 时，代理优先读取完整缓存。缓存未命中时，代理从源站下载到 `.part`，同时向设备发送已经写入的字节。请求同一缓存键的客户端共享下载任务。

## 配置

直接调用 Go 包时，可按下面的例子为单个 Bucket 配置 OSS 驱动。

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
if err != nil {
    return err
}
defer p.Close()
http.Handle("/f/", p.Handler())
return http.ListenAndServe(":7001", nil)
```

## 一个代理访问多个 Bucket

`listen_addr` 用于本机监听，`download_base_url` 用于拼接设备下载地址，`oss_origins` 列出代理可以访问的源站。单个无前缀地址会保留整个对象路径。

```toml
[httpproxy]
enabled           = true
listen_addr       = "0.0.0.0:7001"
download_base_url = "http://192.168.1.10:7001"
cache_dir         = "/appops/dcps/pkg"
max_size_mb       = 2048
ca_dir            = "/appops/dcps/ssl"  # 可选，追加信任回源证书
oss_origins       = [
  "a=https://bucket-2.oss-cn-chengdu.aliyuncs.com",
  "c=https://bucket-3.oss-cn-chengdu.aliyuncs.com",
]
```

| 代理请求 | 回源地址 |
|---|---|
| `/f/a/b.bin` | `https://bucket-2.oss-cn-chengdu.aliyuncs.com/b.bin` |
| `/f/c/b.bin` | `https://bucket-3.oss-cn-chengdu.aliyuncs.com/b.bin` |
| `/f/a/fw/b.bin` | `https://bucket-2.oss-cn-chengdu.aliyuncs.com/fw/b.bin` |

### 源站别名

`a=` 和 `c=` 指定了源站在下载路径中的别名。代理只移除这一段，其余目录结构保持不变。配置中还可以带源站目录，例如 `"a=https://files.example.com/releases"` 会把 `/f/a/fw/app.bin` 映射到 `https://files.example.com/releases/fw/app.bin`。

- 单个源站可以省略别名，此时 `/f/` 后面是完整对象路径。多个源站省略别名时，各自默认使用域名第一段，例如 `bucket-2`。同名时请显式指定不同别名。
- 重复别名会导致配置校验失败。启用别名后，未匹配的下载前缀返回 404。每个前缀对应一个源站，没有轮询或自动切换。
- 同时提供 `oss_ak` 和 `oss_sk` 时，所有源站共用这一对凭据，分别按 Bucket 和 endpoint 签名。签名模式的源站应使用 `https://bucket.endpoint`，不能带显式端口。
- 旧键 `addr`、`self_addr`、`oss` 分别兼容 `listen_addr`、`download_base_url`、`oss_origins`。同一配置项只写其中一个键。源站既可用字符串也可用非空数组。

修改服务 TOML 后需重新运行 `prism gen` 并编译。若宿主已有运行期配置，可以调用 `proxy.SetOrigins([]string{"a=https://one.example", "c=https://two.example"})` 整体替换源站。验证失败时原配置继续生效。替换只作用于当前进程，重启后需要重新应用。

### 下发完整 OSS 地址

在生成的服务里导入 `services/<svc>/httpproxy`。用接收本次下发的在线连接 `peer` 取本机地址，在发送任务时调用 `ProxyURL`。

```go
proxy := httpproxy.Proxy()
rawURL := "https://bucket-2.oss-cn-chengdu.aliyuncs.com/fw/app.tar.zst"
downloadURL := proxy.ProxyURL(rawURL, peer.LocalAddr())
// http://192.168.1.10:7001/f/a/fw/app.tar.zst
```

`ProxyURL` 先匹配协议、主机和端口，再按完整目录边界选择最长的源站路径。它只转换地址。设备请求新地址时，代理才会读取缓存或下载文件。

| 条件 | 返回结果 |
|---|---|
| 源站匹配，已设置 `download_base_url` | 使用该基础地址，保留其中的路径前缀 |
| 源站匹配，未设置基础地址，监听具体主机 | 使用监听主机和 HTTP 端口 |
| 源站匹配，未设置基础地址，监听通配地址 | 使用设备连接的本机 IP 和 HTTP 端口 |
| 代理未启动、找不到源站、地址带查询参数或片段、无法推导可用地址 | 保留原始值 |

带签名查询参数的 URL 会原样返回。业务若把原始 URL 继续下发，设备会直接访问源站。源站下载失败后，代理不会让设备自动改用原地址。配置了 NAT、外部 HTTPS 或路径前缀的部署应显式设置 `download_base_url`，并由外部网关将下载请求转到代理的 `/f/` 路由。

已有对象路径时，可使用生成包的 `httpproxy.URL("a/fw/app.tar.zst")`。它不读取设备连接。若监听 `0.0.0.0:7001` 且未配置基础地址，这个方法会使用 `http://127.0.0.1:7001`。

直接使用 Go 包时，`ProxyURL` 和 `SetOrigins` 需要 `Upstream.Addresses`，驱动为 `url` 或 `oss`。用 `Start` 可从监听地址推导下载地址。自行通过 `New` 挂载 HTTP 服务时，请设置 `Config.DownloadBaseURL`。

## HTTPS 回源证书

`ca_dir` 仅影响 `url` 和 `oss` 驱动的 HTTPS 回源。使用 Go 包时分别设置 `Upstream.URL.CADir` 或 `Upstream.OSS.CADir`。

- 每次 HTTPS 回源都会读取指定目录下的普通 `.pem` 文件，扩展名忽略大小写。不会递归进入子目录，也不会跟随证书文件的符号链接。证书追加到现有信任根，主机名及证书链仍需通过校验。
- 未配置目录、目录不存在或没有符合条件的 PEM 时，继续使用原有信任根。读取目录或证书失败、某个 PEM 不含有效证书时，本次回源失败，服务仍可启动。
- 在同一目录中替换证书，无需重新生成或重启。缓存命中时不会发出 HTTPS 请求，也不会重新读取证书。

## 缓存布局及清理

代理启动时创建 `cache_dir` 及其 `objects/`、`tmp/` 子目录。下表中的哈希是缓存键的 SHA-256 十六进制字符串。地址列表模式下，缓存键包含源站别名、源站地址和对象路径，因此同名文件可以分别缓存。文件名中的哈希不能用作包内容校验值。

| 相对路径 | 用途 |
|---|---|
| `<哈希>.tar.zst` | 对象路径以 `.tar.zst` 结尾的完整升级包 |
| `objects/<哈希>.part` | 下载中的文件及续传断点 |
| `objects/<哈希>.meta` | 缓存键、大小、ETag 及时间信息 |
| `objects/<哈希>.bin` | 其他完整对象及旧版缓存 |

完整升级包写盘同步后，代理用硬链接将文件发布到根目录，写入元数据后移除 `.part`。根目录和 `objects/` 必须在同一个支持硬链接的文件系统中。若根目录存在同名的其他文件，代理会报告提交失败并保留原文件。

重启后，代理会核对根目录升级包的元数据、大小和修改时间。相同缓存键的旧 `.bin` 仍可复用。由旧的单源模板切换到地址列表时，缓存键会改变，首次访问需要重新下载。已缓存的对象不会主动向源站检查更新，发布新版本时请使用新的对象路径。

`Proxy.Close()` 时按 `max_size_mb` 清理已登记的完整对象和对应元数据。该值是关闭时的清理目标，运行期间缓存可能超出目标大小。清理不会按 `*.tar.zst` 扫描根目录，也不会移除下载中的 `.part`。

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
| `GET /status` | 独立程序 `cmd/httpproxy` 提供的运行统计 |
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
├── internal/store/      .part / .bin / .meta / .tar.zst
├── internal/observe/    Counter 实现
└── httpproxy.go        公共门面：Config / New / Handler / Stats
```

`server` 不 import 驱动，驱动不 import `server`；所有 public 子包只依赖
`contract` / `httputil` / `origin`，不依赖 `internal`。
