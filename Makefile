export CGO_ENABLED := 1
export GOFLAGS := -tags=sqlite_fts5

BIN := bin

.PHONY: all build web release docker test test-short race bench lint vet clean dev openapi openapi-check

all: build

# VERSION is the build stamp the server reports and the UI shows: the short
# git commit (plus -dirty), or "dev" without git.
VERSION ?= $(shell git describe --always --dirty 2>/dev/null || echo dev)

build:
	go build -ldflags "-X main.version=$(VERSION)" -o $(BIN)/ ./cmd/...

# web builds the admin UI into internal/ui/dist, which `qt` embeds.
web:
	cd web && npm ci && QT_VERSION=$(VERSION) npm run build
	find internal/ui/dist -mindepth 1 ! -name .keep -delete
	cp -R web/build/. internal/ui/dist/

# openapi regenerates docs/openapi.json from the route table and the web
# UI's types (web/src/lib/api/schema.d.ts) from it.
openapi:
	go test ./internal/api -run '^TestOpenAPIGolden$$' -count=1 -update
	cd web && npm run gen:api

# openapi-check fails when either generated file is stale (make test only
# covers docs/openapi.json; the web types need Node).
openapi-check:
	go test ./internal/api -run '^TestOpenAPIGolden$$' -count=1
	cd web && npm run gen:api
	git diff --exit-code -- web/src/lib/api/schema.d.ts

# release is a qt binary with the web UI inside.
release: web build

# docker builds the deployable image (UI embedded), tagged with the git version.
docker:
	docker build --build-arg VERSION=$(VERSION) -t quick-ticket:$(VERSION) -t quick-ticket:latest .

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
