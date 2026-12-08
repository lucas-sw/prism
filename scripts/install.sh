#!/usr/bin/env bash
# Prism 一键安装：检查环境并安装 prism（单二进制，内含生成器）。
#
#   curl -fsSL https://raw.githubusercontent.com/lucas-sw/prism/main/scripts/install.sh | bash
#   ./scripts/install.sh --check     仅检查，不安装
set -euo pipefail

REPO="github.com/lucas-sw/prism"
VERSION="${PRISM_VERSION:-latest}"
CHECK_ONLY=0
[[ "${1:-}" == "--check" ]] && CHECK_ONLY=1

blue()  { printf '\033[36m%s\033[0m\n' "$*"; }
green() { printf '\033[32m%s\033[0m\n' "$*"; }
red()   { printf '\033[31m%s\033[0m\n' "$*"; }
dim()   { printf '\033[2m%s\033[0m\n' "$*"; }

fail=0
need() { # name cmd hint
  if command -v "$2" >/dev/null 2>&1; then
    green "  ✓ $1"
  else
    red   "  ✗ $1"
    dim   "    $3"
    fail=1
  fi
}

blue "Prism 安装"
echo
blue "① 检查依赖"
need "go (1.21+)"       go             "https://go.dev/dl/"
need "protoc"           protoc         "brew install protobuf  或  apt install protobuf-compiler"
need "protoc-gen-go"    protoc-gen-go  "go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.31.0   # 最低要求，更高版本同样可用"

if ! command -v go >/dev/null 2>&1; then
  red "缺少 Go，无法继续。"
  exit 1
fi

GOBIN="$(go env GOPATH)/bin"
case ":$PATH:" in
  *":$GOBIN:"*) green "  ✓ GOPATH/bin 在 PATH" ;;
  *) red   "  ✗ GOPATH/bin 不在 PATH"
     dim   "    添加：export PATH=\$PATH:$GOBIN"
     fail=1 ;;
esac

echo
if [[ $CHECK_ONLY -eq 1 ]]; then
  [[ $fail -eq 0 ]] && green "环境就绪" || red "环境未就绪"
  exit $fail
fi

blue "② 安装工具"
if [[ $fail -ne 0 ]] && ! command -v protoc-gen-go >/dev/null 2>&1; then
  dim "  安装 protoc-gen-go ..."
  go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.31.0
fi

# has 判断日志文件 $1 里是否命中正则 $2（按文件内容匹配，不是按文件名）。
has() { grep -Eqi -- "$2" "$1"; }

# explain_go_install_failure 根据 stderr 归类失败原因并给出可操作的退路。
# 注意：没有 tag 的模块也能用 @latest（Go 会解析成 v0.0.0-<时间>-<commit> 伪版本），
# 所以「@latest 需要已发布到 Go proxy」不是真实原因，曾经这句话是误报。
explain_go_install_failure() {
  local log="$1"
  red "  go install 失败，真实原因："
  sed 's/^/    /' "$log" >&2

  # 判定顺序很重要：HTTP 状态码与认证类信号比「网络」信号更具体，
  # 必须排在前面——例如 404 日志里也含 proxy.golang.org，否则会被误判为网络问题。
  if has "$log" 'disabled by GOPROXY=off'; then
    dim "    → 当前 GOPROXY=off，无法解析模块。恢复为你们的模块代理后重试："
    dim "        go env -w GOPROXY=<你的模块代理>,direct"
  elif has "$log" 'unknown revision|no matching versions'; then
    dim "    → 目标版本在仓库中不存在（检查 PRISM_VERSION 或该 tag 是否已推送）。"
  elif has "$log" '\b(404|410)\b|not found: module|reading .*@v/.*: '; then
    dim "    → Go proxy 上暂无该模块（仓库可能仍为私有，或 proxy 尚未缓存）。可选："
    dim "        · 用 git 直连安装：GOPROXY=direct ./scripts/install.sh"
    dim "        · 或在克隆目录内本地构建：cd prism && make cli && export PATH=\$PWD/.bin:\$PATH"
  elif has "$log" 'Permission denied|permission denied|terminal prompts disabled|Host key verification|Authentication failed|could not read Username|could not read Password'; then
    dim "    → git 认证失败（仓库可能为私有）。确认凭据可用，或改用 HTTPS + token："
    dim "        git config --global url.\"https://<token>@github.com/\".insteadOf git@github.com:"
  elif has "$log" 'i/o timeout|connection refused|no such host|TLS handshake|proxyconnect|dial tcp|sum.golang.org'; then
    dim "    → 网络无法访问 Go proxy / sumdb，这是受限网络环境最常见的原因。配置可用的模块代理后重试："
    dim "        go env -w GOPROXY=<你的模块代理>,direct"
    dim "        curl -fsSL https://raw.githubusercontent.com/lucas-sw/prism/main/scripts/install.sh | bash"
  else
    dim "    → 未识别的原因，请保留上面的原始输出排查。"
  fi
}

# go_install_collect 执行 go install，把 stderr 收集到 $GO_INSTALL_LOG 供诊断；
# 不再用 2>/dev/null 吞掉真实原因。
GO_INSTALL_LOG="$(mktemp)"
trap 'rm -f "$GO_INSTALL_LOG"' EXIT
go_install_collect() {
  : >"$GO_INSTALL_LOG"
  go install "$@" 2>"$GO_INSTALL_LOG"
}

dim "  安装 prism ..."
if ! go_install_collect "$REPO/cmd/prism@$VERSION"; then
  explain_go_install_failure "$GO_INSTALL_LOG"
  exit 1
fi

echo
blue "③ 验证"
if command -v prism >/dev/null 2>&1; then
  green "  ✓ prism 已就绪（生成器已内置）"
  prism version 2>&1 | head -1 || true

  # Go proxy 上的 @latest 可能仍是旧架构（configs/ + apps/ 布局）。
  # 旧版不认 proto/ 目录，用户会误以为「生成成功但跑不起来/没有日志」，
  # 因此这里显式识别并给出本地构建路径。
  if prism --help 2>&1 | grep -q 'prism add'; then
    echo
    red "  注意：该版本是旧架构（configs/ + apps/ 布局），不认 proto/ 目录。"
    dim "    新架构（proto/ → gen/ → services/）尚未发布到 Go proxy，请从仓库本地构建："
    dim "        git clone git@github.com:lucas-sw/prism.git && cd prism"
    dim "        git checkout refactor/v1-clean && make cli"
    dim "        export PATH=\$PWD/.bin:\$PATH"
  fi
else
  red "  ✗ prism 未找到，请确认 $GOBIN 在 PATH 中"
  exit 1
fi

echo
green "安装完成。"
dim "下一步：prism doctor 检查环境，然后 prism init demo && cd demo && prism gen"
