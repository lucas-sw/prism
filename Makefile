# Prism 库：只负责框架、生成器、架构断言
GOCACHE ?= /tmp/gocache-prism
BIN     := .bin

.PHONY: all build test arch plugin clean

all: build test

build:
	GOCACHE=$(GOCACHE) go build ./...

test:
	GOCACHE=$(GOCACHE) go test ./... -race -count=1 -timeout 120s

arch:
	GOCACHE=$(GOCACHE) go test ./internal/arch/ -v -count=1

# 给业务项目构建生成器二进制
plugin: $(BIN)/protoc-gen-prism

$(BIN)/protoc-gen-prism: $(wildcard cmd/protoc-gen-prism/*.go) go.mod
	@mkdir -p $(BIN)
	GOCACHE=$(GOCACHE) go build -o $@ ./cmd/protoc-gen-prism

clean:
	rm -rf $(BIN)
