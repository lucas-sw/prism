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
LDFLAGS   := -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.buildTime=$(BUILD_TIME)

.PHONY: all build test arch plugin cli doctor clean verify verify-fast

all: build test

build:
	GOCACHE=$(GOCACHE) go build ./...

test:
	GOCACHE=$(GOCACHE) go test ./... -race -count=1 -timeout 120s

arch:
	GOCACHE=$(GOCACHE) go test ./archtest -v -count=1

# 给业务项目构建生成器二进制
plugin: $(BIN)/protoc-gen-prism

$(BIN)/protoc-gen-prism: $(wildcard cmd/protoc-gen-prism/*.go) go.mod
	@mkdir -p $(BIN)
	GOCACHE=$(GOCACHE) go build -o $@ ./cmd/protoc-gen-prism

# prism CLI：脚手架与编排器
cli: $(BIN)/prism

$(BIN)/prism: $(wildcard cmd/prism/*.go) $(wildcard cmd/prism/templates/*.tmpl) go.mod
	@mkdir -p $(BIN)
	GOCACHE=$(GOCACHE) go build -ldflags "$(LDFLAGS)" -o $@ ./cmd/prism

doctor: $(BIN)/prism
	@$(BIN)/prism doctor

# 每次改动后的完整验收：小白流程 + 功能修改 + 架构演进 + example 同步
verify:
	@GOCACHE=$(GOCACHE) ./scripts/verify.sh

# 本地快速迭代（跳过 example 检查）
verify-fast:
	@GOCACHE=$(GOCACHE) ./scripts/verify.sh --fast

clean:
	rm -rf $(BIN)
