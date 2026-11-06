export CGO_ENABLED := 1
export GOFLAGS := -tags=sqlite_fts5

BIN := bin

.PHONY: all build test test-short race bench lint vet clean

all: build

build:
	go build -o $(BIN)/ ./cmd/...

test:
	go test -race ./...

test-short:
	go test -short ./...

bench:
	go test -run '^$$' -bench . -benchmem ./internal/...

vet:
	go vet ./...

lint: vet
	golangci-lint run ./...

clean:
	rm -rf $(BIN)
