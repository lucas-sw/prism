MODULE  := example.com/ogcp-server
GOCACHE ?= /tmp/gocache-prism
BIN     := .bin

.PHONY: gen build run clean

gen: $(BIN)/protoc-gen-prism
	protoc -I proto \
		--go_out=. --go_opt=module=$(MODULE) \
		--descriptor_set_out=$(BIN)/ogcp.desc --include_imports \
		proto/ogcp.proto
	$(BIN)/protoc-gen-prism -descriptor=$(BIN)/ogcp.desc -config=proto/ogcp.toml -role=server -out=.

$(BIN)/protoc-gen-prism:
	@mkdir -p $(BIN)
	cd ../.. && GOCACHE=$(GOCACHE) go build -o $(CURDIR)/$(BIN)/protoc-gen-prism ./cmd/protoc-gen-prism

build: gen
	GOCACHE=$(GOCACHE) go build ./...

run:
	GOCACHE=$(GOCACHE) go run ./cmd/server -config=proto/ogcp.toml

clean:
	rm -rf $(BIN) gen internal/pb prism_test
