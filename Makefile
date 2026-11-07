export CGO_ENABLED := 1
export GOFLAGS := -tags=sqlite_fts5

BIN := bin

.PHONY: all build web release test test-short race bench lint vet clean dev openapi

all: build

build:
	go build -o $(BIN)/ ./cmd/...

# web builds the admin UI into internal/ui/dist, which `qt` embeds.
web:
	cd web && npm ci && npm run build
	find internal/ui/dist -mindepth 1 ! -name .keep -delete
	cp -R web/build/. internal/ui/dist/

# openapi regenerates docs/openapi.json from the route table and the web
# UI's types from it. TestOpenAPIGolden fails when either is stale.
openapi:
	go test ./internal/api -run '^TestOpenAPIGolden$$' -count=1 -update
	cd web && npm run gen:api

# release is a qt binary with the web UI inside.
release: web build

# dev runs qt serve + simulated agents + the Vite dev server (see scripts/dev.sh).
dev: build
	scripts/dev.sh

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
	find internal/ui/dist -mindepth 1 ! -name .keep -delete
