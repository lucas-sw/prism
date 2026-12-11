# httpproxy-selftest

`httpproxy` 的分阶段自测器。默认启动一个受控的本地 HTTP 源站，逐项验证：

```text
HEAD
Range
Full download
Cache hit
Concurrency（同 key 单飞）
Restart reuse（进程重启后复用 .bin）
Failure cooldown（3 次重试 + 503 + Retry-After）
Observer / Stats
HEAD 长度与完整 body 长度一致
```

输出是阶段表，不是只看最后 `ALL PASSED`：

```text
STAGE                  OK   DETAIL
HEAD                   ✓    ok (2.8ms)
Range                  ✓    ok (0.4ms)
Full download          ✓    ok (17.6ms)
Cache hit              ✓    ok (5.8ms)
Concurrency            ✓    ok (1.2ms)
Restart reuse          ✓    ok (5.5ms)
Failure cooldown       ✓    ok (0.6ms)
Observer               ✓    request=19 fetch=1 state=0 ...
Stats                  ✓    requests=10 fetches=2 failed=2 bytes=...
Length                 ✓    head=8388608 body=8388608
```

## 本地自测

```bash
go run ./cmd/httpproxy-selftest
go run ./cmd/httpproxy-selftest -clients 8 -size 33554432
```

默认对象 8MiB，完整下载，验证缓存、并发、重启复用和失败冷却。

## 真实 OSS

### 公共对象 / 预签名 URL

```bash
go run ./cmd/httpproxy-selftest \
  -url 'https://dcpc-oss-dev.oss-cn-chengdu.aliyuncs.com/new-ota/packages/2026/08/1/test-1g.bin' \
  -key test-1g.bin \
  -full=false
```

1GB 对象只走 HEAD + Range，不会完整下载。

### OSS 驱动（AK/SK）

```bash
go run ./cmd/httpproxy-selftest \
  -oss-endpoint oss-cn-chengdu.aliyuncs.com \
  -oss-bucket your-bucket \
  -oss-ak "$OSS_AK" \
  -oss-sk "$OSS_SK" \
  -oss-prefix new-ota/ \
  -key packages/2026/08/1/test-1g.bin \
  -full=false
```

## 参数

| 参数 | 说明 |
|---|---|
| `-url` | URL 模板；含 `{key}` 或固定地址 |
| `-oss-endpoint` / `-oss-bucket` / `-oss-ak` / `-oss-sk` / `-oss-prefix` | OSS 驱动 |
| `-key` | 对象 key |
| `-full` | 是否完整下载；真实大对象建议 `false` |
| `-clients` | 并发客户端数 |
| `-size` | 本地 mock 对象大小 |
| `-timeout` | 单阶段超时 |

## 已知观测缺口

当前 `pkg/httpproxy` 的 `Observer.State` 契约已定义，但内部状态迁移还没有真正上报，
所以自测里 `state=0`。Request / Fetch / Stats 已可验证。
