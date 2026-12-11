# Prism 库：只负责框架、生成器、架构断言
GOCACHE ?= /tmp/gocache-prism
BIN     := .bin

# 版本信息自动取自 git，构建时注入二进制。
#   - 有 tag 且工作区干净：用 tag（如 v0.0.1）
#   - 有 tag 但有未提交改动：v0.0.1-dirty
#   - 无 tag：用短 commit
VERSION   ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT    ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
# DEP_VERSION 是 prism init 写进生成工程 go.mod 的版本，必须是真实存在的 tag。
# 与 VERSION 分开：VERSION 可能是 v0.2.1-dirty 或短 commit，那样写进 go.mod 会解析失败。
DEP_VERSION ?= $(shell git describe --tags --abbrev=0 2>/dev/null || echo v0.2.1)
LDFLAGS   := -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.buildTime=$(BUILD_TIME) \
             -X main.moduleDir=$(CURDIR) -X main.depVersion=$(DEP_VERSION)

.PHONY: all build test arch cli doctor clean verify verify-fast selftest

all: build test

build:
	GOCACHE=$(GOCACHE) go build ./...

test:
	GOCACHE=$(GOCACHE) go test ./... -race -count=1 -timeout 120s

arch:
	GOCACHE=$(GOCACHE) go test ./archtest -v -count=1

# prism CLI：脚手架 + 生成器（单二进制，生成逻辑在 internal/generate 进程内调用）
#
# 刻意 phony：二进制里注入了 git 版本号，按文件时间戳判断会静默复用旧构建。
# go build 自身有缓存，重复执行只多几十毫秒。
cli:
	@mkdir -p $(BIN)
	GOCACHE=$(GOCACHE) go build -ldflags "$(LDFLAGS)" -o $(BIN)/prism ./cmd/prism

doctor: cli
	@$(BIN)/prism doctor

selftest:
	GOCACHE=$(GOCACHE) go run ./cmd/httpproxy-selftest

# 每次改动后的完整验收：小白流程 + 功能修改 + 架构演进 + example 同步
verify:
	@GOCACHE=$(GOCACHE) ./scripts/verify.sh

# 本地快速迭代（跳过 example 检查）
verify-fast:
	@GOCACHE=$(GOCACHE) ./scripts/verify.sh --fast

clean:
	rm -rf $(BIN)
