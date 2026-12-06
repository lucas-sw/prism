MODULE  := example.com/ceis-client
PROTO   := ceis
CMD     := client
GOCACHE ?= /tmp/gocache-prism
BIN     := .bin

.PHONY: gen build bin run clean

# 生成协议胶水与工程装配（proto/<name>.proto + proto/<name>.toml）
gen: $(BIN)/protoc-gen-prism
	protoc -I proto \
		--descriptor_set_out=$(BIN)/$(PROTO).desc --include_imports \
		proto/$(PROTO).proto
	$(BIN)/protoc-gen-prism -descriptor=$(BIN)/$(PROTO).desc \
		-config=proto/$(PROTO).toml -role=client -out=. -module=$(MODULE)

$(BIN)/protoc-gen-prism:
	@mkdir -p $(BIN)
	@if [ -f ../../Makefile ]; then \
		(cd ../.. && GOCACHE=$(GOCACHE) go build -o $(CURDIR)/$(BIN)/protoc-gen-prism ./cmd/protoc-gen-prism); \
	else \
		GOCACHE=$(GOCACHE) go install github.com/lucas-sw/prism/cmd/protoc-gen-prism@latest && \
		cp "$$(go env GOPATH)/bin/protoc-gen-prism" $(BIN)/; \
	fi

# 类型检查
build: gen
	GOCACHE=$(GOCACHE) go build ./...

# 编译可执行文件
bin: gen
	@mkdir -p $(BIN)
	GOCACHE=$(GOCACHE) go build -o $(BIN)/$(notdir $(MODULE)) ./cmd/$(CMD)

run: bin
	./$(BIN)/$(notdir $(MODULE)) -config=proto/$(PROTO).toml

clean:
	rm -rf $(BIN) gen internal/pb
