#!/usr/bin/env bash
# 每次改动后的完整验收：小白流程 + 功能修改 + 架构演进 + example 同步检查。
#
#   ./scripts/verify.sh            全部执行
#   ./scripts/verify.sh --fast     跳过示例工程（本地快速迭代）
#
# 任一环节失败即退出非零。
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
FAST=0
[[ "${1:-}" == "--fast" ]] && FAST=1

PASS=0
FAIL=0
FAILED_ITEMS=()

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
step "go build ./..."   env GOCACHE="${GOCACHE:-/tmp/gocache-prism}" go build ./...
step "go vet ./..."     env GOCACHE="${GOCACHE:-/tmp/gocache-prism}" go vet ./...
if [[ -z "$(gofmt -l cmd/ pkg/ docs/*.go 2>/dev/null)" ]]; then
  ok "gofmt 无差异"
else
  bad "gofmt 有未格式化文件"
  gofmt -l cmd/ pkg/ docs/*.go 2>/dev/null | sed 's/^/      /'
fi

# ---------------------------------------------------------------------------
blue "② 单元测试与架构断言"
# ---------------------------------------------------------------------------
step "go test ./... -race" env GOCACHE="${GOCACHE:-/tmp/gocache-prism}" go test ./... -race -count=1 -timeout 300s
# e2e 测试会调用 go build，与上面的并发测试互相干扰，因此单独顺序执行。
step "go test -tags e2e（生成-编译集成）" env GOCACHE="${GOCACHE:-/tmp/gocache-prism}" go test -tags e2e ./cmd/prism -count=1 -timeout 300s
step "archtest 架构断言"    env GOCACHE="${GOCACHE:-/tmp/gocache-prism}" go test ./archtest -count=1

# ---------------------------------------------------------------------------
blue "③ 构建 CLI 与插件"
# ---------------------------------------------------------------------------
step "构建 .bin/prism"             make -C "$ROOT" cli
step "构建 .bin/protoc-gen-prism"  make -C "$ROOT" plugin
export PATH="$ROOT/.bin:$PATH"

# 插件版本一致性：避免 PATH 里的旧插件掩盖问题
PLUGIN="$(command -v protoc-gen-prism)"
if [[ "$PLUGIN" == "$ROOT/.bin/protoc-gen-prism" ]]; then
  ok "protoc-gen-prism 指向仓库 .bin"
else
  bad "protoc-gen-prism 使用了外部路径：$PLUGIN"
fi

# ---------------------------------------------------------------------------
blue "④ 小白流程：从零跑通（configs 布局）"
# ---------------------------------------------------------------------------
D="$WORK/demo"
mkdir -p "$D/configs/group"
cd "$D"

# 先写契约，再 init —— 这是新的标准流程。
cat > configs/group/group.proto <<'EOF'
syntax = "proto3";
package group;
option go_package = "example.com/verify/protocol/group;grouppb";

message LoginReq { string client_id = 1; }
message LoginAns { bool ok = 1; }
message ReportReq { string device_id = 1; }
message ReportAns { bool accepted = 1; }
EOF

cat > configs/group/group.server.toml <<'EOF'
port = 19500

[[command]]
group      = "group"
initiator  = "client"
req_cmd    = 0x01
req_msg    = "LoginReq"
resp_cmd   = 0x81
resp_msg   = "LoginAns"
bind_field = "client_id"

[[command]]
group     = "group"
initiator = "client"
req_cmd   = 0x10
req_msg   = "ReportReq"
resp_cmd  = 0x90
resp_msg  = "ReportAns"
EOF

cat > configs/group/group.client.toml <<'EOF'
port   = 19500
target = "group-server"

[[command]]
group      = "group"
initiator  = "client"
req_cmd    = 0x01
req_msg    = "LoginReq"
resp_cmd   = 0x81
resp_msg   = "LoginAns"
bind_field = "client_id"

[[command]]
group     = "group"
initiator = "client"
req_cmd   = 0x10
req_msg   = "ReportReq"
resp_cmd  = 0x90
resp_msg  = "ReportAns"
EOF

step "prism init（从已有 configs）"  "$ROOT/.bin/prism" init -module example.com/verify
step "init 不生成空 prism.toml"     test ! -f prism.toml

step "prism config check"      "$ROOT/.bin/prism" config check
step "prism gen"               "$ROOT/.bin/prism" gen
step "fs: protocol/<group>/server 存在" test -f protocol/group/server/group_prism.go
step "fs: protocol/<group>/client 存在" test -f protocol/group/client/group_prism.go
step "fs: apps/<group>-server 四层"     test -f apps/group-server/controller/group/controller.go
step "fs: apps/<group>-client 四层"     test -f apps/group-client/service/group/service.go

# 依赖与编译
go mod tidy >/dev/null 2>&1
BEFORE=$(git -C "$ROOT" rev-parse --short HEAD 2>/dev/null || echo "")
# 用本地 replace 编译（不依赖远端 tag）
go mod edit -replace "github.com/lucas-sw/prism=$ROOT"
step "go build ./..." env GOFLAGS=-mod=mod GOCACHE="${GOCACHE:-/tmp/gocache-prism}" go build ./...

# ---------------------------------------------------------------------------
blue "⑤ 功能修改：增字段 / 增命令"
# ---------------------------------------------------------------------------
# ① 新增字段
cat > configs/group/group.proto <<'EOF'
syntax = "proto3";
package group;
option go_package = "example.com/verify/protocol/group;grouppb";

message LoginReq { string client_id = 1; }
message LoginAns { bool ok = 1; }
message ReportReq { string device_id = 1; string location = 2; }
message ReportAns { bool accepted = 1; }
message StatusReq { string device_id = 1; }
message StatusAns { string state = 1; }
EOF

# ② 新增命令（两端同步加）
for f in configs/group/group.server.toml configs/group/group.client.toml; do
  cat >> "$f" <<'EOF'

[[command]]
group     = "group"
initiator = "client"
req_cmd   = 0x11
req_msg   = "StatusReq"
resp_cmd  = 0x91
resp_msg  = "StatusAns"
EOF
done

step "增字段+增命令后 prism gen"  "$ROOT/.bin/prism" gen

# service 里补齐新方法（模拟用户改业务）
cat > apps/group-server/service/group/service.go <<'EOF'
package group

import (
	"context"
	"errors"

	pb "example.com/verify/protocol/group"
)

var ErrNotImplemented = errors.New("service: not implemented")

type Service struct{}

func New() *Service { return &Service{} }

func (s *Service) LoginReq(ctx context.Context, clientId string) (*pb.LoginAns, error) {
	return &pb.LoginAns{Ok: true}, nil
}

// 参数与 controller 的转发一致：按 message 字段顺序，clientId 不在其中。
func (s *Service) ReportReq(ctx context.Context, deviceId string, location string) (*pb.ReportAns, error) {
	return &pb.ReportAns{Accepted: true}, nil
}

func (s *Service) StatusReq(ctx context.Context, deviceId string) (*pb.StatusAns, error) {
	return &pb.StatusAns{State: "online"}, nil
}
EOF
cat > apps/group-server/controller/group/controller.go.keep <<'EOF'
EOF
rm -f apps/group-server/controller/group/controller.go.keep

# 重新生成以刷新 controller（方法签名随 proto 变化）
step "改业务后重新 gen"          "$ROOT/.bin/prism" gen
step "增字段+增命令后可编译"     env GOFLAGS=-mod=mod GOCACHE="${GOCACHE:-/tmp/gocache-prism}" go build ./...
echo "$BEFORE" > /dev/null

# ---------------------------------------------------------------------------
blue "⑥ 架构演进：新增协议（第二个 group）"
# ---------------------------------------------------------------------------
mkdir -p configs/stat
cat > configs/stat/stat.proto <<'EOF'
syntax = "proto3";
package stat;
option go_package = "example.com/verify/protocol/stat;statpb";

message LoginReq { string client_id = 1; }
message LoginAns { bool ok = 1; }
message OnlineReq { string device_id = 1; }
message OnlineAns { bool online = 1; }
EOF
cat > configs/stat/stat.server.toml <<'EOF'
port = 19501
EOF
cat > configs/stat/stat.client.toml <<'EOF'
port   = 19501
target = "stat-server"
EOF
# 命令由用户写
for pair in "server:19501" "client:19501"; do
  role="${pair%%:*}"
  file="configs/stat/stat.${role}.toml"
  if [[ "$role" == "client" ]]; then
    printf 'port   = 19501\ntarget = "stat-server"\n' > "$file"
  else
    printf 'port = 19501\n' > "$file"
  fi
  cat >> "$file" <<'EOF'

[[command]]
group      = "stat"
initiator  = "client"
req_cmd    = 0x01
req_msg    = "LoginReq"
resp_cmd   = 0x81
resp_msg   = "LoginAns"
bind_field = "client_id"

[[command]]
group     = "stat"
initiator = "client"
req_cmd   = 0x10
req_msg   = "OnlineReq"
resp_cmd  = 0x90
resp_msg  = "OnlineAns"
EOF
done

step "新增协议后 prism config check"  "$ROOT/.bin/prism" config check
step "新增协议后 prism gen"           "$ROOT/.bin/prism" gen
step "新协议产物存在"                 test -f protocol/stat/server/stat_prism.go
step "新服务目录存在"                 test -d apps/stat-server
step "新增协议后可编译"               env GOFLAGS=-mod=mod GOCACHE="${GOCACHE:-/tmp/gocache-prism}" go build ./...

# ---------------------------------------------------------------------------
blue "⑦ 生成幂等性"
# ---------------------------------------------------------------------------
"$ROOT/.bin/prism" gen >/dev/null 2>&1
SNAP1=$(find protocol apps internal -type f -exec md5sum {} + 2>/dev/null | sort | md5sum)
"$ROOT/.bin/prism" gen >/dev/null 2>&1
SNAP2=$(find protocol apps internal -type f -exec md5sum {} + 2>/dev/null | sort | md5sum)
if [[ "$SNAP1" == "$SNAP2" ]]; then
  ok "连续两次 gen 产物一致"
else
  bad "gen 不幂等"
fi

# ---------------------------------------------------------------------------
blue "⑧ Example 是否落后于当前生成器"
# ---------------------------------------------------------------------------
if [[ $FAST -eq 1 ]]; then
  dim "跳过示例工程检查（--fast）"
else
  for ex in "$ROOT"/example/*/; do
    name="$(basename "$ex")"
    (
      cd "$ex" || exit 1
      cp -r . /tmp/ex-before-$$ 2>/dev/null
      "$ROOT/.bin/prism" gen >/dev/null 2>&1 || exit 1
      GOFLAGS=-mod=mod GOCACHE="${GOCACHE:-/tmp/gocache-prism}" go build ./... || exit 1
      GOFLAGS=-mod=mod "$ROOT/.bin/prism" check || exit 1
    )
    if [[ $? -eq 0 ]]; then
      ok "example/$name: gen + build + check"
    else
      bad "example/$name 失败"
    fi
  done
  # 生成后仓库是否有 diff（说明 example 落后）。
  #
  # .pb.go 由 protoc-gen-go 生成，其内容随插件版本变化
  # （v1.28 与 v1.36 的结构不同），属本机工具链差异，不代表 example 落后。
  # 因此只比较 prism 自身产物（非 .pb.go 文件）的变化。
  cd "$ROOT"
  changed="$(git diff --name-only -- example/ | grep -v '\.pb\.go$' || true)"
  if [[ -z "$changed" ]]; then
    ok "example 的 prism 产物无 diff（已同步）"
  else
    bad "example 的 prism 产物有 diff（已落后，需提交）"
    printf '%s\n' "$changed" | head -5 | sed 's/^/      /'
  fi
  # .pb.go 仅提示工具链版本差异，不判失败
  if [[ -n "$(git diff --name-only -- example/ | grep '\.pb\.go$' || true)" ]]; then
    dim "注意：.pb.go 因本机 protoc-gen-go 版本（$(protoc-gen-go --version 2>/dev/null | awk '{print $2}')）而重写，不影响判断"
  fi
  # 只还原工具链引起的 .pb.go 差异；prism 产物有 diff 时保留，便于用户提交。
  git checkout -- 'example/**/proto/*.pb.go' 2>/dev/null || true
fi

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
