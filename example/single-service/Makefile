# single-service：单服务示例（configs/ 是唯一契约来源，结构由 prism gen 生成）
ROOT    := ../..
PRISM   := $(ROOT)/.bin/prism
GOCACHE ?= /tmp/gocache-prism
export PATH := $(abspath $(ROOT)/.bin):$(PATH)

.PHONY: tools gen build check run regen

tools:
	@mkdir -p $(ROOT)/.bin
	cd $(ROOT) && GOCACHE=$(GOCACHE) go build -o .bin/prism ./cmd/prism

gen: tools
	$(PRISM) gen

build: gen
	GOCACHE=$(GOCACHE) go build ./...

check: tools
	$(PRISM) check

run: build
	GOCACHE=$(GOCACHE) go run .


regen: tools
	@$(PRISM) gen >/dev/null
	@git -C $(ROOT) diff --quiet -- example/single-service && echo "✓ 生成幂等" || \
	 (echo "✗ 生成不稳定"; git -C $(ROOT) diff --stat -- example/single-service; exit 1)
