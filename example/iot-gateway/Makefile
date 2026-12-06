# iot-gateway：IoT 网关业务项目（结构全部由 prism 工具生成）
ROOT    := ../..
PRISM   := $(ROOT)/.bin/prism
GOCACHE ?= /tmp/gocache-prism
export PATH := $(abspath $(ROOT)/.bin):$(PATH)

.PHONY: tools gen build vet check run test regen

tools:
	@mkdir -p $(ROOT)/.bin
	cd $(ROOT) && GOCACHE=$(GOCACHE) go build -o .bin/prism ./cmd/prism
	cd $(ROOT) && GOCACHE=$(GOCACHE) go build -o .bin/protoc-gen-prism ./cmd/protoc-gen-prism

gen: tools
	$(PRISM) gen

build: gen
	GOCACHE=$(GOCACHE) go build ./...

vet: gen
	GOCACHE=$(GOCACHE) go vet ./...

check: tools
	$(PRISM) check

run: build
	GOCACHE=$(GOCACHE) go run .

test: tools
	GOCACHE=$(GOCACHE) go test ./... -v -race -count=1

regen: tools
	@$(PRISM) gen >/dev/null
	@git -C $(ROOT) diff --quiet -- example/iot-gateway && echo "✓ 生成幂等" || \
	 (echo "✗ 生成不稳定"; git -C $(ROOT) diff --stat -- example/iot-gateway; exit 1)
