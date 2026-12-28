export CGO_ENABLED := 1
export GOFLAGS := -tags=sqlite_fts5

BIN := bin

.PHONY: all build web web-build demo release docker test test-web test-clients test-short race bench eval-search lint vet clean dev run openapi openapi-check site site-dev

all: build

# VERSION is the build stamp the server reports and the UI shows: the short
# git commit (plus -dirty), or "dev" without git.
VERSION ?= $(shell git describe --always --dirty 2>/dev/null || echo dev)

build:
	go build -ldflags "-X main.version=$(VERSION)" -o $(BIN)/ ./cmd/...

# web builds the admin UI into internal/ui/dist, which `qt` embeds.
web:
	cd web && npm ci
	$(MAKE) --no-print-directory web-build

# web-build is web without `npm ci` (the smoke suite's global setup runs it,
# from inside a running Playwright, whose node_modules npm ci would delete).
web-build:
	cd web && CUTIE_VERSION=$(VERSION) npm run build
	find internal/ui/dist -mindepth 1 ! -name .keep -delete
	cp -R web/build/. internal/ui/dist/

# demo builds the live demo (T-259): the web UI on its in-browser simulator,
# with the demo banner, into web/build-demo; never embedded in qt. Its
# index.html, copied to 404.html, is the SPA fallback GitHub Pages serves for
# deep links. release.yml deploys it to demo.cutie.sh from a release tag;
# scripts/deploy-demo.sh checks and publishes it.
demo:
	cd web && npm ci
	cd web && CUTIE_VERSION=$(VERSION) npm run build:demo
	cp web/build-demo/index.html web/build-demo/404.html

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

# site builds the public site (site/: the marketing home page and the docs) into
# site/build: every page prerendered to HTML. It is not embedded in qt and no other target uses it.
site:
	cd site && npm ci && npm run build

# site-dev serves the site with Astro's dev server on HOST (default 0.0.0.0), port SITE_PORT
# (default 5190).
site-dev:
	[ -d site/node_modules ] || (cd site && npm ci)
	cd site && HOST=$(or $(HOST),0.0.0.0) npm run dev

# release is a qt binary with the web UI inside.
release: web
	$(MAKE) --no-print-directory build

# docker builds the deployable image (UI embedded), tagged with the git version.
docker:
	docker build --build-arg VERSION=$(VERSION) -t cutie:$(VERSION) -t cutie:latest .

# dev runs qt serve + simulated agents + the Vite dev server (see scripts/dev.sh).
dev: build
	scripts/dev.sh

# run serves a throwaway workspace (.cutie/run) and prints its URL and token
# (see scripts/run.sh).
run: build
	scripts/run.sh

test:
	go test -race ./...

# test-web runs the Playwright smoke suite (web/e2e). Its global setup builds
# qt with the UI and serves a temp workspace on a free port.
test-web:
	[ -x web/node_modules/.bin/playwright ] || (cd web && npm ci)
	cd web && npm run test:e2e

# test-clients runs the real Claude Code, OpenCode and Codex against qt mcp
# setup (TestRealClients in cmd/qt): on demand and in its CI job only, since
# it spends API money. It needs ANTHROPIC_API_KEY + CUTIE_E2E_CLAUDE_MODEL,
# CUTIE_E2E_OPENCODE_MODEL + CUTIE_E2E_OPENCODE_KEY_VAR + the provider key that
# names, and CODEX_API_KEY + CUTIE_E2E_CODEX_MODEL (a client missing any is
# skipped), read from ENV_FILE when that file exists; nothing is echoed.
# -timeout covers the retries: 6 cases, each up to two 4-minute model runs.
ENV_FILE ?= .env
test-clients: build
	@set -a; [ ! -f "$(ENV_FILE)" ] || . "$(abspath $(ENV_FILE))"; set +a; \
	CUTIE_TEST_CLIENTS=1 CUTIE_BIN="$(abspath $(BIN)/qt)" go test -count=1 -timeout 55m -v -run '^TestRealClients$$' ./cmd/qt

test-short:
	go test -short ./...

# bench runs the benchmarks: on demand only, never in `make test` or CI (see
# AGENTS.md). BENCH narrows them (BENCH=Claim); BENCHFLAGS=-count=10 gives
# benchstat enough samples.
BENCH ?= .
bench:
	go test -run '^$$' -bench '$(BENCH)' -benchmem $(BENCHFLAGS) ./internal/...

# eval-search runs the search eval (cmd/qteval, data in eval/search): on
# demand only, never in `make test` or CI. EVALFLAGS=-update records the
# result as the new baseline.
eval-search:
	go run ./cmd/qteval $(EVALFLAGS)

vet:
	go vet ./...

lint: vet
	golangci-lint run ./...

clean:
	rm -rf $(BIN)
	find internal/ui/dist -mindepth 1 ! -name .keep -delete
