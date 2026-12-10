#!/usr/bin/env bash
# 每次改动后的完整验收：仓库自检 + 小白流程 + 功能修改 + 架构演进。
#
#   ./scripts/verify.sh            全部执行
#   ./scripts/verify.sh --fast     只跑仓库自检（①-③），跳过生成流程（④-⑦）
#
# 任一环节失败即退出非零。
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
FAST=0
[[ "${1:-}" == "--fast" ]] && FAST=1

PASS=0
FAIL=0
FAILED_ITEMS=()
GC="${GOCACHE:-/tmp/gocache-prism}"

blue()  { printf '\033[36m%s\033[0m\n' "$*"; }
green() { printf '\033[32m  ✓ %s\033[0m\n' "$*"; }
red()   { printf '\033[31m  ✗ %s\033[0m\n' "$*"; }
dim()   { printf '\033[2m    %s\033[0m\n' "$*"; }

ok()   { green "$1"; PASS=$((PASS+1)); }
bad()  { red "$1"; FAIL=$((FAIL+1)); FAILED_ITEMS+=("$1"); }

# step 执行一个检查项：名字 + 命令
step() {
  local name="$1"; shift
  if "$@" >/tmp/verify-out 2>&1; then
    ok "$name"
    return 0
  fi
  bad "$name"
  sed 's/^/      /' /tmp/verify-out | head -12
  return 1
}

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

# ---------------------------------------------------------------------------
blue "① 仓库自身：构建与静态检查"
# ---------------------------------------------------------------------------
cd "$ROOT"
step "go build ./..."   env GOCACHE="$GC" go build ./...
step "go vet ./..."     env GOCACHE="$GC" go vet ./...
if [[ -z "$(gofmt -l cmd/ pkg/ internal/ archtest/ docs/*.go 2>/dev/null)" ]]; then
  ok "gofmt 无差异"
else
  bad "gofmt 有未格式化文件"
  gofmt -l cmd/ pkg/ internal/ archtest/ docs/*.go 2>/dev/null | sed 's/^/      /'
fi

# ---------------------------------------------------------------------------
blue "② 单元测试与架构断言"
# ---------------------------------------------------------------------------
step "go test ./... -race" env GOCACHE="$GC" go test ./... -race -count=1 -timeout 300s
step "archtest 架构断言"   env GOCACHE="$GC" go test ./archtest -count=1
if [[ $FAST -eq 0 ]]; then
  # 生成-编译-运行集成：会调用 go build，与上面的并发测试互相干扰，单独顺序跑。
  step "生成性 e2e（生成 → 编译 → 起进程）" env GOCACHE="$GC" \
    go test ./internal/gen -run 'TestC2C|TestCustomCodecEndToEnd|TestCISSCodecEndToEnd|TestServiceHandle' -count=1 -timeout 300s
fi

# ---------------------------------------------------------------------------
blue "③ 构建 CLI"
# ---------------------------------------------------------------------------
step "构建 .bin/prism" make -C "$ROOT" cli
export PATH="$ROOT/.bin:$PATH"
PRISM="$ROOT/.bin/prism"

if command -v protoc-gen-prism >/dev/null 2>&1; then
  dim "注意：PATH 中残留旧插件 $(command -v protoc-gen-prism)，prism gen 已不再使用它，可安全删除"
else
  ok "未安装旧版 protoc-gen-prism 插件"
fi

if [[ $FAST -eq 1 ]]; then
  blue "④-⑦ 已按 --fast 跳过"
else

# ---------------------------------------------------------------------------
blue "④ 小白流程：init → 改契约 → gen → build"
# ---------------------------------------------------------------------------
D="$WORK/demo"
mkdir -p "$D"
cd "$D"

step "prism init（生成可跑工程）" "$PRISM" init -m example.com/verify

# 改契约：登录（bind）+ 上报
cat > proto/echo/echo.proto <<'EOF'
syntax = "proto3";
package echo;

message LoginReq { string client_id = 1; }
message LoginAns { bool ok = 1; }
message ReportReq { string device_id = 1; }
message ReportAns { bool accepted = 1; }
EOF

cat > proto/echo/echo.server.toml <<'EOF'
name   = "group_server"
listen = "tcp://127.0.0.1:19500"
proto  = "echo.proto"

[[route]]
from     = "client"
req      = "LoginReq"
resp     = "LoginAns"
req_cmd  = 0x01
resp_cmd = 0x81
bind     = "client_id"

[[route]]
from     = "client"
req      = "ReportReq"
resp     = "ReportAns"
req_cmd  = 0x10
resp_cmd = 0x90
EOF

cat > proto/echo/echo.client.toml <<'EOF'
name   = "group_client"
dial   = "tcp://127.0.0.1:19500"
proto  = "echo.proto"

[[route]]
from     = "client"
req      = "LoginReq"
resp     = "LoginAns"
req_cmd  = 0x01
resp_cmd = 0x81
bind     = "client_id"
kind     = "once"
EOF

# init 铺的是 echo_server/echo_client 骨架，换成我们自己的服务名
rm -rf services/echo_server services/echo_client internal/pb/echo internal/boot/echo_server internal/boot/echo_client

step "prism check（契约 + 领域隔离）" "$PRISM" check
step "prism gen"                      "$PRISM" gen
step "fs: internal/pb/<group>"        test -f internal/pb/echo/echo.pb.go
step "fs: internal/pb/z_prism.go"     test -f internal/pb/echo/z_prism.go
step "fs: internal/boot/z_boot.go"    test -f internal/boot/z_boot.go
step "fs: internal/boot/<svc>/z_run"  test -f internal/boot/group_server/z_run.go
step "fs: internal/boot/<svc>/z_bind" test -f internal/boot/group_server/z_bind.go
step "fs: app/common/log.go"          test -f app/common/log.go
step "fs: services/<svc>/handler"     test -f services/group_server/handler/z_handler.go
step "fs: 旧布局不再出现"             test ! -d services/group_server/store -a ! -d services/group_server/model

go mod tidy >/dev/null 2>&1
go mod edit -replace "github.com/lucas-sw/prism=$ROOT"
step "生成工程 go build ./..." env GOFLAGS=-mod=mod GOCACHE="$GC" go build ./...

# ---------------------------------------------------------------------------
blue "⑤ 功能修改：增字段 / 增命令"
# ---------------------------------------------------------------------------
cat > proto/echo/echo.proto <<'EOF'
syntax = "proto3";
package echo;

message LoginReq { string client_id = 1; }
message LoginAns { bool ok = 1; }
message ReportReq { string device_id = 1; string location = 2; }
message ReportAns { bool accepted = 1; }
message StatusReq { string device_id = 1; }
message StatusAns { string state = 1; }
EOF

for f in proto/echo/echo.server.toml proto/echo/echo.client.toml; do
  cat >> "$f" <<'EOF'

[[route]]
from     = "client"
req      = "StatusReq"
resp     = "StatusAns"
req_cmd  = 0x11
resp_cmd = 0x91
EOF
done

step "增字段+增命令后 prism gen" "$PRISM" gen
step "fs: 新报文文件已生成"      test -f services/group_server/handler/status.go

# 用户补业务方法（模拟真实改法：一报文一文件）
cat > services/group_server/handler/status.go <<'EOF'
package handler

import (
	"context"

	pb "example.com/verify/internal/pb/echo"
)

// Status 处理 StatusReq。
func (h *Handler) Status(ctx context.Context, req *pb.StatusReq) (*pb.StatusAns, error) {
	return &pb.StatusAns{State: "online"}, nil
}
EOF

step "改业务后重新 gen"     "$PRISM" gen
step "增字段+增命令后可编译" env GOFLAGS=-mod=mod GOCACHE="$GC" go build ./...

# ---------------------------------------------------------------------------
blue "⑥ 架构演进：新增协议（第二个分组 + 两个服务）"
# ---------------------------------------------------------------------------
mkdir -p proto/stat
cat > proto/stat/stat.proto <<'EOF'
syntax = "proto3";
package stat;

message OnlineReq { string device_id = 1; }
message OnlineAns { bool online = 1; }
EOF

cat > proto/stat/stat.server.toml <<'EOF'
name   = "stat_server"
listen = "tcp://127.0.0.1:19501"
proto  = "stat.proto"

[[route]]
from     = "client"
req      = "OnlineReq"
resp     = "OnlineAns"
req_cmd  = 0x01
resp_cmd = 0x81
EOF

cat > proto/stat/stat.client.toml <<'EOF'
name   = "stat_client"
dial   = "tcp://127.0.0.1:19501"
proto  = "stat.proto"

[[route]]
from     = "client"
req      = "OnlineReq"
resp     = "OnlineAns"
req_cmd  = 0x01
resp_cmd = 0x81
kind     = "periodic"
interval = "5s"
EOF

step "新增协议后 prism check" "$PRISM" check
step "新增协议后 prism gen"   "$PRISM" gen
step "fs: 新协议 pb"          test -f internal/pb/stat/z_prism.go
step "fs: 新服务 boot"        test -d internal/boot/stat_server
step "fs: 新服务目录"         test -d services/stat_server
step "新增协议后可编译"       env GOFLAGS=-mod=mod GOCACHE="$GC" go build ./...

# ---------------------------------------------------------------------------
blue "⑦ 生成幂等性"
# ---------------------------------------------------------------------------
"$PRISM" gen >/dev/null 2>&1
SNAP1=$(find proto services app internal -type f -exec md5sum {} + 2>/dev/null | sort | md5sum)
"$PRISM" gen >/dev/null 2>&1
SNAP2=$(find proto services app internal -type f -exec md5sum {} + 2>/dev/null | sort | md5sum)
if [[ "$SNAP1" == "$SNAP2" ]]; then
  ok "连续两次 gen 产物一致"
else
  bad "gen 不幂等"
fi

fi  # --fast

# ---------------------------------------------------------------------------
echo
blue "验收汇总"
echo "  通过: $PASS"
echo "  失败: $FAIL"
if [[ $FAIL -gt 0 ]]; then
  red "未通过的项："
  for i in "${FAILED_ITEMS[@]}"; do printf '    - %s\n' "$i"; done
  exit 1
fi
green "全部通过"
