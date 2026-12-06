MODULE  := example.com/ogcp-client
GOCACHE ?= /tmp/gocache-prism
BIN     := .bin
BIN_DIR ?= $(BIN)
CMD     := sim

.PHONY: gen build bin run clean

gen: $(BIN_DIR)/protoc-gen-prism
	protoc -I proto \
		--go_out=. --go_opt=module=$(MODULE) \
		--descriptor_set_out=$(BIN_DIR)/ogcp.desc --include_imports \
		proto/ogcp.proto
	$(BIN_DIR)/protoc-gen-prism -descriptor=$(BIN_DIR)/ogcp.desc -config=proto/ogcp.toml -role=client -out=.

$(BIN_DIR)/protoc-gen-prism:
	@mkdir -p $(BIN_DIR)
	cd ../.. && GOCACHE=$(GOCACHE) go build -o $(CURDIR)/$(BIN)/protoc-gen-prism ./cmd/protoc-gen-prism

# 编译到 .bin/，可直接运行
bin: gen
	@mkdir -p $(BIN)
	GOCACHE=$(GOCACHE) go build -o $(BIN)/ogcp-cp ./cmd/$(CMD)

# build 只做类型检查
build: gen
	GOCACHE=$(GOCACHE) go build ./...

run: bin
	./$(BIN)/ogcp-cp -config=proto/ogcp.toml

clean:
	rm -rf $(BIN) gen internal/pb prism_test
