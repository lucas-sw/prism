MODULE  := example.com/ceis-client
GOCACHE ?= /tmp/gocache-prism
BIN     := .bin

.PHONY: gen build run clean

gen: $(BIN)/protoc-gen-prism
	protoc -I proto \
		--go_out=. --go_opt=module=$(MODULE) \
		--descriptor_set_out=$(BIN)/ceis.desc --include_imports \
		proto/ceis.proto
	$(BIN)/protoc-gen-prism -descriptor=$(BIN)/ceis.desc -config=proto/ceis.toml -role=client -out=.

$(BIN)/protoc-gen-prism:
	@mkdir -p $(BIN)
	cd .. && GOCACHE=$(GOCACHE) go build -o $(CURDIR)/$(BIN)/protoc-gen-prism ./cmd/protoc-gen-prism

build:
	GOCACHE=$(GOCACHE) go build ./...

run:
	GOCACHE=$(GOCACHE) go run ./cmd/client -config=configs/client.toml

clean:
	rm -rf $(BIN) gen internal/pb
