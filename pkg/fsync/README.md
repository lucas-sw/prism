# fsync

导入 `github.com/lucas-sw/prism/pkg/fsync`。换版或设备迁移可直接使用两个独立函数，无需启动后台任务、配置缓存或传入 context。

```go
target := fsync.Target{
    Endpoint: "https://backup.example.org/device/001/config",
    Token: os.Getenv("BACKUP_TOKEN"),
}
id, err := fsync.CompressUpload("/data/export", target)
if err != nil { return err }
// 平台保存 id，换机后通过可信通道把 id 交给新设备。
return fsync.DownloadExtract(target, id, "/data/config-v2")
```

- CompressUpload 将稳定目录内的所有普通文件打包为 tar.zst，上传到 `releases/<SHA-256>.tar.zst`，返回小写十六进制摘要。每次上传完整快照。请使用独立前缀和专用导出目录，避免打包密钥、运行中的 SQLite 或其他运行数据。遇到链接或特殊文件会失败，空目录不会保留。
- DownloadExtract 用 GET 下载并核对可信摘要，解压到临时目录，再重命名为目标目录。目标父目录必须存在，目标目录必须不存在，同一路径由调用方串行操作。拒绝越界路径、链接和重复文件。文件权限为 0600，原文件属主可执行时为 0700。使用 DownloadExtract 时，切换、服务重启和回滚由上层管理。
- 默认最多 4096 个文件，压缩包大小和原文件总大小各自不得超过 Target.MaxBytes（默认 8 MiB）。压缩包在内存中处理。zstd 使用单并发和 1 MiB 窗口。摘要校验依赖可信的版本 ID，不能代替发布方身份认证。
- 两个函数会读写磁盘和网络，未启动订阅，也不持有跨调用状态。

## 运行示例

在 Prism 根目录运行 [示例](../../examples/fsync/main.go)。默认启动临时 HTTP 服务，完成打包上传、下载解压并打印还原后的 JSON。

```sh
go run ./examples/fsync
```

云端示例使用已有桶，通过环境注入 FSYNC_AK、FSYNC_SK 和 FSYNC_BUCKET，按实际地域任选一条执行。会在桶的 prism-example/releases/ 下写入一个样例对象并读回，保留对象供检查。

```sh
FSYNC_PROVIDER=oss   FSYNC_REGION=cn-hangzhou go run ./examples/fsync
FSYNC_PROVIDER=obs   FSYNC_REGION=cn-north-4  go run ./examples/fsync
FSYNC_PROVIDER=qiniu FSYNC_REGION=cn-east-1   go run ./examples/fsync
```

```go
target := fsync.Target{Store: &fsync.ObjectStore{
    Provider: "oss", Region: "cn-hangzhou",
    Bucket: os.Getenv("FSYNC_BUCKET"), Prefix: "device/001/config",
    AccessKey: os.Getenv("FSYNC_AK"), SecretKey: os.Getenv("FSYNC_SK"),
}}
```

Store 与 Endpoint、Token 互斥。使用 HTTPS 虚拟主机和 S3 SigV4，桶名限单个 DNS 标签。凭据只授予对应前缀所需的读写权限，设备时钟需准确。参考 [阿里云 OSS](https://help.aliyun.com/zh/oss/developer-reference/use-aws-sdks-to-access-oss)、[华为云 OBS](https://support.huaweicloud.com/obs_faq/obs_faq_0274.html)、[七牛云 Kodo](https://developer.qiniu.com/kodo/4093/s3-authentication)。本地测试模拟请求，真实桶联调需要有效的凭据。

## 可选的增量同步

需要常驻同步时，每个实例管理一个源目录或一份 SQLite 库，复用相同的 Target 类型。此模式按变化文件逐个上传，不自动生成换版压缩包。

| 来源 | 本地订阅 | 缓存及上报单位 |
| --- | --- | --- |
| 普通目录 | fsnotify 递归监听目录，200 ms 聚合变化 | 相对路径对应的最新完整文件，SHA-256 去重 |
| SQLite | 外部 Litestream 0.5 持续捕获 WAL，写专用本地副本目录 | 保留相对路径的 LTX 快照、增量文件及合并文件 |

## 普通文件

```go
s, err := fsync.New(fsync.Config{
    Dir: "/data/export",
    CacheDir: "/data/fsync-cache",
    Target: fsync.Target{
        Endpoint: "https://backup.example.org/device/001/files",
        Token: os.Getenv("BACKUP_TOKEN"),
        MaxBytes: 16 << 20,
    },
    BatchSize: 20,
    Interval: time.Minute,
    Include: func(path string) bool { return strings.HasSuffix(path, ".json") },
    OnError: func(err error) { log.Print(err) },
})
if err != nil { return err }
return s.Run(ctx)
```

Dir 是受信任的已有目录，业务建议通过写临时文件再原子重命名发布。跳过符号链接。自定义 Include 替换默认规则，默认跳过常见 SQLite 后缀、WAL、SHM、journal、.tmp。不可将实时数据库交给普通文件模式。源目录使用专用导出区，避免包含密钥。请勿允许不可信进程修改源及缓存目录。

## 换板恢复

用 S2 的常驻 Syncer 接收恢复命令。平台提供受信任的 S1 读取目标、相对路径和原始文件 SHA-256。S2 的上传目标始终为创建时的 Target。不要让外部命令任意指定凭据或读取地址。

```go
s1 := fsync.Target{Endpoint: "https://backup.example.org/S1"}
s2, err := fsync.New(fsync.Config{
    Target: fsync.Target{Endpoint: "https://backup.example.org/S2"},
    Dir: "/data/export", CacheDir: "/data/cache", BatchSize: 16,
})
if err != nil { return err }
// 在已运行 s2.Run(ctx) 的进程中，命令处理函数只需调用这一行。
return s2.ReplaceFile(s1, "network/config.json", expectedSHA256)
```

- ReplaceFile 读取 S1/network/config.json，经校验后用同目录的临时文件原子替换本地 network/config.json，其他本地文件不变。只允许符合 Include 的普通文件。S1 和 S2 也可以是同一桶内不同的 Store.Prefix。
- 驱动等待在途 PUT 结束，暂停后续上报和入队，清空本任务的待传缓存及已确认索引，再下载替换。随后重扫整个同步目录，所有符合规则的文件按 BatchSize 分批重新上传至 S2。下载或校验失败时保留原文件，返回错误并从原目录重建队列。清缓存会丢弃仅存于缓存的待传文件。
- 已运行的 Run 会继续按周期工作。手动模式由调用方继续调 Report。请勿从 Include、HTTP 回调中重入替换操作。同步期间的业务写入、进程重载由调用方管理。
- 整目录换版用 `backup, err := s2.ReplaceSnapshot(s1, id)`。id 来自 CompressUpload。必须使用独立配置目录，提前暂停业务写入，排除设备身份和密钥。整个目录被替换，包括未被 Include 选中的本地文件。仅支持提供原子目录交换的 Linux、macOS 文件系统。backup 非空表示已交换，原目录保留在此路径，由调用方确认后清理。重扫报错也要检查 backup。不会删除远端旧对象。
- 两种接口都拒绝操作 Litestream 同步任务。在线 SQLite 库请走下方独立恢复流程。

## SQLite

```go
s, err := fsync.NewSQLite(fsync.Config{
    Dir: "/data/replicas/001/config",
    CacheDir: "/data/fsync-cache",
    Target: fsync.Target{
        Endpoint: "https://backup.example.org/device/001/config/v1",
        Token: os.Getenv("BACKUP_TOKEN"),
        MaxBytes: 16 << 20,
    },
    BatchSize: 20,
    Interval: time.Minute,
}, "/data/config.db", "/usr/local/bin/litestream")
if err != nil { return err }
return s.Run(ctx)
```

需安装 Litestream，二进制路径传空时从 PATH 查找。测试版本为 0.5.21。启动后执行 litestream replicate，将已存在的 SQLite 库持续复制到本地 file 副本。Litestream 会开启 WAL 和管理检查点，先确认应用连接的锁等待策略、磁盘空间和兼容性。仅使用可整体备份的库。每库独占全新的副本目录和远端前缀，后续重启复用两者。更换源库时换新目录与前缀，避免混入旧链。不能对 LTX 使用 Include。

服务端按原相对路径保存，例如 ltx/9/...ltx。恢复时先将完整前缀下载到一个新目录，再用兼容版本恢复到新文件并检查。

```sh
litestream restore -o /tmp/verify.db file:///tmp/downloaded-replica
sqlite3 /tmp/verify.db 'PRAGMA integrity_check;'
```

## 调度

- Run(ctx) 阻塞运行，同时订阅和上报。取消上下文停止，返回 context.Canceled。Litestream 意外退出会返回错误，调用方负责重启。
- 已有 Prism Timer 时，启动一个 Watch(ctx) 协程并处理返回错误。周期回调调用 Report(ctx)，不用再启动 Run。只有 Watch 或 Run 启动 Litestream。
- 启动订阅时扫描一次，之后按文件变化更新本地队列，每 10 分钟全量核对本地。Scan(ctx) 可手动触发本地核对。Pending() 返回待传相对路径。扫描不会发送数据。
- BatchSize 指定每轮最多尝试的文件数，0 表示本轮处理全部待传路径。逐个 PUT 并确认，遇到失败继续轮转。默认每分钟上报，空队列不请求。Report 串行处理待传路径，失败留到下轮。成功时只确认相同内容，传输期间的新修改保留。OnError 可能被订阅和推送协程并发调用，需快速返回。
- CacheDir 必须位于源目录之外，每个源和目标组合只允许一个写入实例。待传内容与摘要保存在本地 JSON，成功后仅保留索引。源文件删除不删除远端，已缓存的待传副本仍会补发。

## 接收端约定

服务端由使用方提供。请求为 PUT {Endpoint}/{逐段转义的相对路径}，请求体为文件原始字节，Content-Type 为 application/octet-stream，X-Content-SHA256 为小写十六进制内容摘要。可选 Authorization Bearer 仅限 HTTPS。默认请求超时 30 秒，不跟随重定向。服务端须验证身份、隔离设备目录、拒绝越界路径，校验摘要并原子保存成功后返回 200、201 或 204。请求可能重复，服务端须支持幂等覆盖。202 及其他状态码不确认。

## 增量同步边界

- 后台任务仅做单向推送。普通文件无块级差量，每个路径保留最新观察值。文件间没有原子提交。远端被清空时需停机重建缓存和完整基线。
- 单文件上限默认 8 MiB，可通过 MaxBytes 调整。SQLite 要覆盖最大 LTX 快照和合并文件。超限报错，不能视为已完成备份。内存按单文件处理，JSON 编码有额外开销。
- 缓存及接收端无自动容量治理。需监控积压、磁盘空间、恢复链完整性，尤其是 LTX 长期保留及离线情况。远端仅在完整基线和连续增量都到达后才可恢复。未提供双向合并、远端保留策略、远端校验巡检或自动恢复。

## 验证

```sh
go test -race ./pkg/fsync
go test -bench . -benchmem ./pkg/fsync
# 另需 sqlite3 CLI 和 Litestream 0.5
LITESTREAM_BIN=/usr/local/bin/litestream go test -race -count=1 -v ./pkg/fsync
```
