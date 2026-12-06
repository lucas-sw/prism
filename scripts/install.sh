#!/usr/bin/env bash
# Prism 一键安装：检查环境并安装 prism 与 protoc-gen-prism。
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
need "protoc-gen-go"    protoc-gen-go  "go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.31.0"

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

dim "  安装 protoc-gen-prism ..."
if [[ "$VERSION" == "latest" ]]; then
  go install "$REPO/cmd/protoc-gen-prism@latest" 2>/dev/null || {
    red "  go install 失败（@latest 需要模块已发布到 Go proxy）"
    dim "  本地开发请改用：make plugin"
    exit 1
  }
else
  go install "$REPO/cmd/protoc-gen-prism@$VERSION"
fi

dim "  安装 prism CLI ..."
go install "$REPO/cmd/prism@latest" 2>/dev/null || true

echo
blue "③ 验证"
if command -v protoc-gen-prism >/dev/null 2>&1; then
  green "  ✓ protoc-gen-prism 已就绪"
  protoc-gen-prism -h 2>&1 | head -1 || true
else
  red "  ✗ protoc-gen-prism 未找到，请确认 $GOBIN 在 PATH 中"
  exit 1
fi

echo
green "安装完成。"
dim "下一步：prism doctor 检查环境，或 cd example/single-service && make test"
