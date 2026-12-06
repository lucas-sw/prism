# multi-service：5 服务实战验证工程
ROOT    := ../..
PRISM   := $(ROOT)/.bin/prism
GOCACHE ?= /tmp/gocache-prism

.PHONY: tools gen build check run test clean

tools: $(PRISM)

$(PRISM):
	@mkdir -p $(ROOT)/.bin
	cd $(ROOT) && GOCACHE=$(GOCACHE) go build -o .bin/prism ./cmd/prism
	cd $(ROOT) && GOCACHE=$(GOCACHE) go build -o .bin/protoc-gen-prism ./cmd/protoc-gen-prism

gen: tools
	PATH=$(ROOT)/.bin:$$PATH $(PRISM) gen

build: gen
	GOCACHE=$(GOCACHE) go build ./...

check: tools
	PATH=$(ROOT)/.bin:$$PATH $(PRISM) check

run: build
	GOCACHE=$(GOCACHE) go run .

test: tools
	GOCACHE=$(GOCACHE) go test ./... -race -count=1

clean:
	rm -rf .bin
