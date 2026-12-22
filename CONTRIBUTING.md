# Contributing

Thanks for your interest in cutie. Read the [README](README.md) first for
what it is, the [docs](site/src/content/docs/docs/) for how it behaves, and [`docs/design.md`](docs/design.md) before changing
behaviour: section 12 ("Decisions made during the build-out") overrides
anything earlier in that file. [`AGENTS.md`](AGENTS.md) states the product
principles and the invariants that are easy to break. It is written for
coding agents, and humans will find it just as useful.

## Before you start

For anything bigger than a small fix, open an issue first so we can agree
on the approach. cutie is deliberately small and fast. Custom-field engines,
workflow designers, plugin systems and per-ticket permissions are non-goals
(see `AGENTS.md`), so a change that adds them will be declined, however well
it is built.

## Setup

You need Go and a C toolchain, because CGO is required (`mattn/go-sqlite3`),
and Node 26 for the web UI and the site (`.nvmrc` names the version, so `nvm use`
picks it up).

```sh
./setup-worktree.sh   # web dependencies; idempotent
make build            # bin/qt and the dev tools
make release          # qt with the web UI inside (needs Node 26)
make run              # serve a throwaway workspace (.cutie/run); prints its URL and an admin token
make dev              # qt serve + simulated agents + the web UI's dev server on :5180
make site-dev         # the marketing site and docs on :5190 (HOST, default 0.0.0.0)
```

**Use `make`, not bare `go test` or `go build`.** The `sqlite_fts5` build tag
is required and the Makefile sets it. Without it the store panics at start.

## Checks to run before opening a pull request

```sh
make test             # go test -race ./...
make vet
gofmt -l internal cmd # prints nothing when clean
```

Also, depending on what you changed:

- **A route or wire type:** `make openapi`, then `make openapi-check`.
- **The docs or marketing site (`site/`, needs Node 26):** `cd site && npm run check && npm run build`.
  The CLI reference is generated: after changing a command, `make build` then
  `cd site && npm run gen:cli`.
- **The web UI (`web/`):** `cd web && npm run check` (0 errors), then
  `make test-web` for the Playwright smoke suite.
- **Search ranking, the FTS schema or the query handling:** `make eval-search`.
- **The hot path** (engine apply/commit, claim, the store commit path, the
  HTTP/MCP request path): `make bench`. Don't run benchmarks otherwise.
- **`internal/store`, the `Tenant` commit path, `internal/watch`, or
  cursor/resume handling:** the chaos harness,
  `make build && bin/qtchaos -duration 2m`, which must print `PASS`.

`make test` skips the S3 blob store suite unless `CUTIE_TEST_S3_ENDPOINT` names
an S3-compatible server. CI uses a SeaweedFS sidecar. Locally, with no config (SeaweedFS's S3 API is open then, so any key works):

```sh
podman run -d --rm --name cutie-seaweed -p 127.0.0.1:8333:8333 chrislusf/seaweedfs:4.52 mini -dir=/data -ip=127.0.0.1 -ip.bind=0.0.0.0 -master.telemetry=false
export CUTIE_TEST_S3_ENDPOINT=http://127.0.0.1:8333 CUTIE_TEST_S3_KEY=cutie-test CUTIE_TEST_S3_SECRET=cutie-test
make test   # CUTIE_TEST_S3_REQUIRE=1 makes an unreachable endpoint fail instead of skip
```

CI runs gofmt, vet and the race-enabled tests on every pull request.

## Conventions

- **Tests use real SQLite in temp dirs.** Never mock the store.
- **Mutations are events.** A new one needs an event type, a payload that
  replays (`internal/engine/replay.go`) and the web reducer updated.
- **Responses stay terse.** New fields go behind `fields=`.
- **Schema changes** go in numbered migrations.
- **Docs move with behaviour.** Update `docs/design.md`, the README and the docs
  (`site/src/content/docs/docs/`) when
  behaviour or operations change.
- **Commit messages** are short and conventional: `fix(cli): say why when a
  socket path is too long`, `docs: add MIT license`.
- Keep each pull request to one change, with a description of what and why.

## Naming

The app is **cutie**, always lowercase. `qt` names only the binary. See
`AGENTS.md` for what that means for env vars, headers and paths.

## Licensing of contributions

By submitting a contribution you agree that it is licensed under the
project's [MIT License](LICENSE). There is no contributor agreement to sign.

## Security issues

Do not open a public issue for a vulnerability. See
[SECURITY.md](SECURITY.md).
