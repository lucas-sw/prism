# multi-service：5 服务实战验证工程（全部由 prism 工具生成结构）
ROOT    := ../..
PRISM   := $(ROOT)/.bin/prism
GOCACHE ?= /tmp/gocache-prism
export PATH := $(abspath $(ROOT)/.bin):$(PATH)

.PHONY: tools gen build check run test regen clean

tools:
	@mkdir -p $(ROOT)/.bin
	cd $(ROOT) && GOCACHE=$(GOCACHE) go build -o .bin/prism ./cmd/prism
	cd $(ROOT) && GOCACHE=$(GOCACHE) go build -o .bin/protoc-gen-prism ./cmd/protoc-gen-prism

# 结构与生成物唯一来源：prism gen
gen: tools
	$(PRISM) gen

build: gen
	GOCACHE=$(GOCACHE) go build ./...

check: tools
	$(PRISM) check

run: build
	GOCACHE=$(GOCACHE) go run .

test: tools
	GOCACHE=$(GOCACHE) go test ./... -race -count=1

# 二次生成必须零 diff（幂等）
regen: tools
	@$(PRISM) gen >/dev/null
	@find apps internal main.go -name '*.go' -newer go.mod | head -1 >/dev/null; \
	 git -C $(ROOT) diff --quiet -- example/multi-service && echo "✓ 生成幂等" || \
	 (echo "✗ 生成不稳定"; git -C $(ROOT) diff --stat -- example/multi-service; exit 1)

clean:
	rm -rf .bin
