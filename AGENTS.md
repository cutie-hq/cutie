# cutie

A headless ticketing service for teams of agents: atomic claims with leases,
dependency-driven readiness, watch-with-cursor, batch transactions, and terse
responses. **Simplicity and speed are the product.** One Go binary (`qt`) is
the CLI, the server (`qt serve`) and the admin tool (`qt admin`); a SvelteKit
admin UI is embedded in it.

**The app is cutie; `qt` names only its binary.** The binaries, their
commands and flags, and the `qt-cli` device label keep `qt`. Everything else
that names the app says cutie: `CUTIE_*` env vars (the Qt toolkit owns
`QT_*`), `X-Cutie-*` headers, `cutie_` tokens, `.cutie/`, `~/.config/cutie`,
the `cutie` MCP server and its `cutie:*` skills. cutie is always lowercase,
except in the team settings files `CUTIE.md` and `CUTIE.local.md`, which are
uppercase like `README.md` and `AGENTS.md`.

Read `docs/design.md` before changing semantics. §12 ("Decisions made during
the build-out") overrides anything earlier in that file.

## Why this exists

It started from frustration with how slow Jira and GitHub Issues are for teams
of agents, and a goal: an ultra-fast, simple, **hosted** (teams, not
local-only) ticketing service built for agentic systems. Two findings shaped
everything:

1. **Agents are slowed by turns and tokens, not server milliseconds.** An
   agent's time goes to LLM inference, which takes seconds per turn, so 300 ms
   vs 3 ms per call barely registers. What agents do feel is round trips per
   task, payload size (every byte is input tokens), and polling. So we
   optimise in this order: **fewer turns → fewer tokens → lower latency.**
2. **Raw speed is table stakes; agent-native semantics are the
   differentiator.** Linear is already fast for humans, and trackers built
   for people are shaped around people reading boards. cutie is shaped around
   what an agent does: atomic `claim_next` with leases, compare-and-set
   writes, batch transactions with temp ids, watch-with-cursor, and
   token-cheap responses.

### Principles: test every change against these

- **One call per agent intent.** If a common workflow takes several calls
  (find → read → claim → confirm), add or reshape an operation rather than
  documenting the sequence. `complete` returns what it unblocked; CAS failures
  return the current state, so no re-read is needed.
- **Terse by default.** The default ticket read is about 100 bytes, against a
  target of under 300 tokens. New fields go behind `fields=`. Never echo
  request data, and never send nulls or empty values.
- **Dependencies must drive behaviour, not document intent.** Jira, GitHub
  and GitLab can record blocked-by links, but finding the most urgent ticket
  that nothing blocks means fetching tickets and following links over many
  turns, and turns are what we minimise. Here `claim_next` refuses blocked
  work, `ready` is computed, cycles are rejected at write time with the loop
  named, and `get_plan` returns parallel waves.
- **Keep the ticket small.** The fields are title, body, status, assignee,
  priority, labels, parent, depends_on, links and meta. Extensibility comes
  from `key:value` labels and `meta`, never from a custom-field engine.
  Labels carry a value (`area:api`, `kind:bug`) that you can filter on, with
  `area:*` matching any value.
- **Separate concepts stay separate:**
  - `parent` (a tree of decomposition) vs `depends_on` (a DAG of ordering);
  - `assignee` (ownership) vs `lease` (who is working on this stage right
    now, which expires on its own);
  - `links` carry no scheduling meaning.
- **No workflow engine.** There are four fixed categories (todo / active /
  done / cancelled), and all logic keys off the category. Teams name their own
  statuses, and many can share a category. Transitions are open, because
  agents send work backwards. Every status is a claim queue, which is how
  impl → review → QA hand-offs work. "Blocked" is derived, never a status.
- **Coarse permissions.** Workspace-level read/write/admin, evaluated in
  O(1), with no per-ticket ACLs.
- **The data is tiny, so keep it in memory.** One writer per workspace, reads
  from RAM, an event log as the source of truth, group-committed durability.
  No query planner or ORM on the hot path.
- **Measure p99, not averages.** Jira's problem is the 2-second tail.
  Targets: server p99 under 5 ms, same-region round trip p99 under 8 ms,
  1 tool call to pick up and start a ticket.
- **The API is the product.** The web UI is an admin view over the same API
  and stream. It must not grow semantics the API lacks.

Non-goals: custom-field engines, workflow designers, plugin systems,
fine-grained permissions, cross-workspace dependencies, and being a
human-first product.

## Commands

```sh
./setup-worktree.sh  # bootstrap a fresh checkout or worktree (web deps); idempotent, silent
make build        # bin/qt, bin/qtload, bin/qtchaos, bin/qtsim, bin/qteval
make test         # go test -race ./...   — always via make (see below)
make test-web     # Playwright UI smoke suite (web/e2e): builds, serves a temp workspace; < ~30 s
make test-clients # real Claude Code + OpenCode + Codex vs qt mcp setup; ON DEMAND ONLY (see Verifying changes)
make bench        # hot-path benchmarks, ON DEMAND ONLY (see Verifying changes); BENCH=Claim narrows
make eval-search  # search relevance eval, ON DEMAND ONLY; EVALFLAGS=-update records the baseline
make vet          # go vet ./...
gofmt -l internal cmd
make web          # build web/ into internal/ui/dist (embedded by qt)
make release      # web + build: qt with the UI inside
make dev          # qt serve + qtsim agents + Vite on :5180 (scripts/dev.sh)
make run          # qt serve on a throwaway workspace (.cutie/run); prints URL + admin token
make openapi      # regenerate docs/openapi.json + web/src/lib/api/schema.d.ts
make openapi-check  # fail if either generated file is stale
make site         # marketing site + docs (site/) prerendered into site/build; never embedded in qt
make site-dev     # marketing site + docs on Astro's dev server :5190 (HOST, default 0.0.0.0)

cd web && npm run check      # svelte-check; must be 0 errors
cd web && npm run dev:mock   # UI on the in-browser simulator, no server
cd web && npm run storybook  # Storybook on :6006 (stories in src/stories, msw-mocked); build-storybook in CI
cd web && npm run gen:api    # only the TS types, from docs/openapi.json
```

- **Never run bare `go test` / `go build`.** The `sqlite_fts5` build tag is
  required and the Makefile sets it (`GOFLAGS=-tags=sqlite_fts5`); without it
  the store panics at init. Outside make: `GOFLAGS=-tags=sqlite_fts5 go test ...`.
- CGO is required (`mattn/go-sqlite3`).
- gopls often reports stale "undefined" errors in this repo after edits; trust
  `make build` / `make vet`, not the editor diagnostics.

## Layout

| Path | What |
|---|---|
| `cmd/qt` | CLI, `serve`, `admin` (one binary); local boards (`init.go`: `qt init`; `local.go`: the `qt serve --db` socket daemon; `ui.go`: `qt ui`), `qt mcp` stdio bridge (`mcpbridge.go`), the board resolution chain (`target.go`) |
| `cmd/qtload` | load generator; verifies invariants from the event log |
| `cmd/qtchaos` | fault-injection harness (kill/stop/term, network faults, a change-feed follower) |
| `cmd/qtsim` | dev data: seeds realistic tickets, runs paced agents and a triage bot |
| `cmd/qteval` | search relevance eval over `eval/search` (corpus, blind cases, baseline) |
| `internal/engine` | in-memory state, ops, replay, the single-writer `Tenant` |
| `internal/store` | per-workspace SQLite (WAL), migrations, FTS5 |
| `internal/tenant` | registry: loads/evicts workspaces |
| `internal/control` | system DB: workspaces, tokens (sha256 at rest), auth cache |
| `internal/watch` | event hub (ring + backfill) behind SSE, long-poll and WebSocket |
| `internal/api` | HTTP API (`http.go`), service layer, `/v1/snapshot` + `/v1/ws` (`ws.go`) |
| `internal/mcp` | MCP over streamable HTTP at `/mcp` |
| `internal/mcpsetup` | `qt mcp setup`'s client adapters: one file per MCP client (Claude Code, OpenCode, Codex) plus the registry |
| `internal/ui` | `go:embed all:dist` + SPA handler; `dist/` is build output (only `.keep` is committed) |
| `web/` | SvelteKit + shadcn-svelte admin UI |
| `site/` | public site: Astro (the marketing home page, with Svelte components) and the Starlight docs at `/docs/`, every page prerendered, own npm package; not embedded in `qt`. `.github/workflows/site.yml` deploys it to GitHub Pages at https://cutie.sh on pushes to `main` that change `site/`, `install.sh`, `install.ps1` or `.nvmrc`, or `web/`, the `Makefile`, `scripts/deploy-demo.sh` or the workflow itself (it also builds and checks the live demo, which only a release deploys). User docs are Markdown in `site/src/content/docs/docs/`; `reference/cli.md` is generated (`npm run gen:cli`) |
| `deploy/tofu` | OpenTofu VM deployment |
| `docs/adding-a-harness.md` | maintainer procedure for adding an agent harness (Claude Code, OpenCode, Codex so far): every touch point, how to probe it, the live QA |

## Server invariants (easy to break)

- **Single writer per workspace.** `engine.Tenant` drains up to 256 commands,
  applies them under the write lock with an undo journal, commits once, then
  publishes and acks, so an acked write is already on the change feed. No
  other code path may mutate state.
- **Events are the source of truth.** Every mutation is an event; tables are
  projections. `qt admin verify` replays the log and must reproduce them
  exactly. A new mutation needs an event type, a payload that replays
  (`engine/replay.go`), and the web reducer updated.
- **Event payloads:** `ticket.created` carries the full field map;
  `ticket.updated` carries only changed fields plus `version`, with cleared
  values explicit (`""` for no parent or assignee, `[]`). Labels travel by name,
  statuses by name *and* `status_id`. `lease.*` carry holder, `status_id`,
  `expires_at`. Lease events do not bump `version`. `comment.added` carries
  `outcome` (`passed`/`failed`) only when the comment reports a stage's result.
- **Reads can be one group commit ahead of durability.** A snapshot's `seq`
  may exceed the hub's committed cursor; `/v1/ws` waits (`AwaitCursor`) before
  `CheckCursor` instead of resetting. Watch/changes deliver committed events
  only.
- **Cursor resets.** Resuming with a `since`/`since_ts` that doesn't match
  history (restore, rebuild) is `cursor_reset` (HTTP 410 / WS close 4410); the
  client reloads.
- **Strict input.** Unknown JSON fields are rejected on purpose.
- Priority is `0–3`, 0 most urgent. A status change releases the lease.
  Containers (tickets with open children) are not claimable.
- Schema changes go in numbered migrations: workspace DBs in
  `internal/store/migrations/NNNN_*.sql`, the control DB (`system.db`) in
  `internal/control/migrations/NNNN_*.sql`, both run by `internal/sqlmigrate`.
  Opening refuses a DB newer than the binary; admin tools refuse a DB at a
  different schema version than the binary.

## Auth

- Bearer tokens `cutie_...`, scopes `read` / `write` / `admin`. Auth is cached;
  revoking a token clears the cache.
- **Browser sessions:** OIDC sign-in (`/v1/auth/oidc/login`, when `qt serve`
  has `--oidc-*`) or `POST /v1/session {token}` creates a server-side session;
  cookie `cutie_session` holds its id, **never a token** (HttpOnly,
  SameSite=Strict, Secure behind TLS). Sessions resolve through the same
  auth cache as tokens and end with their token or person. The cookie is
  accepted on `/v1/*` and `/v1/ws` only; **`/mcp` is bearer-only**.
- **CLI device login** (`qt auth login`, OIDC servers only): the CLI polls
  `/v1/auth/device/token`; a browser *session* (never a bearer) approves
  at `/device` (an OIDC session, per the rule below); the poll mints a
  `kind='device'` token as the approving session's person, write by
  default, lapsing after 90 days idle, and replacing that device's previous
  one.
- Tokens are owned by the person who minted them and act as them; any scope
  manages its own, admins everyone's. Removing a person revokes their tokens.
- **Tokens never create tokens**: only an OIDC session or the server's
  `qt admin token add|rotate` mints or rotates, or approves a device or MCP
  sign-in. `api.(*Server).mintOwner` is the one guard and the only reader of
  `qt serve --insecure-token-minting` (`CUTIE_INSECURE_TOKEN_MINTING=1`), the
  opt-in that lets a token or token sign-in do it, owning the result as the
  minting token's owner (else its principal); a CI token never mints. There is
  no lineage: revoking a token revokes exactly it. `Me.can_mint` tells the UI.
- OIDC tests use an in-test provider (`internal/api/oidc_test.go`,
  `web/e2e/oidc-issuer.ts`), never a real one.
- Cookie-authenticated unsafe methods and WebSocket upgrades must pass
  `sameOrigin()` (`Sec-Fetch-Site`, else Origin host == Host). Browsers send
  no `Sec-Fetch-Site` on WS handshakes, so **proxies must preserve `Host`**
  (the Vite proxy deliberately has no `changeOrigin`).
- `/v1/ws` and `/v1/watch` re-authenticate before each batch and after each
  keepalive (WS ping 20 s, SSE comment 15 s): a revoked credential gets no
  further events, and an idle stream ends at its next keepalive (WS: close
  4401).
- **Local boards** (`qt init`, a `.cutie/db` next to the repo) are served by a
  `qt serve --db` daemon on a Unix socket only: no token, admin scope, actor
  from `X-Cutie-As`. Only `api.Server.LocalHandler` reads that header; never
  give that handler to a TCP listener: `qt ui` (`cmd/qt/ui.go`) reaches it
  only by proxying from its own listener behind `api.LocalUIGuard` (Host
  check, key cookie, same origin). One daemon per db (flock on
  `.cutie/db.lock`) keeps the single writer across processes.
- MCP's `X-Cutie-Project` header (on every request) sets the client's default
  project; it grants nothing.

## Web UI (`web/`)

- Svelte 5 runes only. Performance is a feature: 20k tickets with agents at
  20× must stay ~60 fps.
- `lib/store.svelte.ts` is the board store: `SvelteMap` of tickets, changes
  queued and applied once per animation frame, optimistic `patch` with rollback.
  Server state arrives as full post-images (`Change`), never diffs.
- `lib/api/schema.d.ts` is generated from `docs/openapi.json`
  (`make openapi`); never edit it by hand. Only `lib/api/types.ts` imports
  it: that module gives the schemas friendly aliases (`WriteResult`,
  `UpdateInput`, `Priority`, ...), and the rest of the app imports wire types
  from there. Never hand-write a wire shape; add an alias when a call needs
  one, and annotate every request with them (`req<Res, Body>`).
- `lib/types.ts` holds UI-owned shapes (`Ticket` with interned label ids,
  `Change`, `Snapshot`, `TicketPatch`) built on those aliases, and
  re-exports the wire types the UI uses as-is.
- `lib/backend/transport.ts` is the seam. `http.ts` (`HttpBackend`) loads
  `/v1/snapshot`, follows `/v1/ws`, and folds server diffs into a shadow map
  to produce post-images; label names are interned to stable numeric ids.
  `mock.ts` (`MockBackend`) is an in-browser simulator and must keep
  implementing the same interface.
- Drag and drop changes **status only, never priority** (product decision);
  order within a status is claim order (priority, then age).
- Read-only scope hides/disables every write affordance (`board.canWrite`);
  statuses need `board.isAdmin`.
- Routes: `(app)/` holds board, list, graph and settings behind the backend
  boot; `/signin` stands alone.
- The graph view lays out in a web worker (`lib/graph/layout.ts`, pure: type
  imports only, since the worker bundle gets no SvelteKit plugins).
- npm dependencies are pinned to exact versions.

## Verifying changes

- Go: `make test` (race), `make vet`, gofmt. After changing a route or a
  wire type: `make openapi`, then `make openapi-check` once committed. API tests run against real
  SQLite in temp dirs — never mock the store.
- MCP tests are a smoke suite. `TestMCPSmoke` calls every registered tool at
  least once, and its guard fails on any tool it doesn't call, so a new tool
  needs one happy-path call there. Add a failure case only when the response
  shape matters. Edge-case semantics belong in `internal/engine` tests.
- The chaos harness is for crash/recovery code, not everyday changes. Run it
  (and require `PASS`) only when touching `internal/store`, the `Tenant`
  commit/ack path, `internal/watch`, or cursor/resume
  handling (`/v1/ws`, watch, changes):
  `make build && bin/qtchaos -duration 2m` (`-seed N` reproduces a schedule;
  `-scenario restore|evict` for targeted cases). Engine semantics that only
  emit existing event types are covered by `make test`: the store round-trip
  test replays the log and checks the projections match.
- UI changes: `npm run check`, then drive the real stack (`make dev`, or
  `bin/qt serve` + `bin/qtsim -speed 20` against a production build) in
  Playwright. Check frame times, not just correctness; compare the browser's
  board to a fresh `/v1/snapshot` after reconnects. Those two checks stay
  manual Playwright-MCP passes.
- UI smoke suite: `make test-web` (CI runs it with `npm run check`). It is a
  release gate that must stay small (design.md §12):
  - every main UI interaction once, on its happy path;
  - failures only for conditions pinned on purpose (read-only, reconnect,
    dependency cycle);
  - a new UI interaction adds one step to the spec for its surface, not a new
    spec;
  - a bug fix adds no UI spec unless it is one of those pinned conditions;
    otherwise its test belongs in Go or in the store logic;
  - fully parallel on one shared server: each spec makes its own tickets and
    asserts only on them, never on the shared board as a whole;
  - under ~30 s.
- **Real MCP clients: `make test-clients`** (`TestRealClients`; skipped in
  `make test`). It runs the real `claude`, `opencode` and `codex` against
  `qt mcp setup` on a hosted and a local board, and checks the board.
  - `.github/workflows/test-clients.yml` runs it weekly and unattended,
    and by hand (`workflow_dispatch`, from `main` only), on the latest
    client versions, never on pull requests. It runs under the
    `test-clients-weekly` Environment (no reviewers, `main` only), which
    holds the variables below, the keys as secrets. On demand, dispatch
    it or run it locally.
  - CI variables: `ANTHROPIC_API_KEY` (an API key or a `claude setup-token`
    token) with `CUTIE_E2E_CLAUDE_MODEL`; `CUTIE_E2E_OPENCODE_MODEL` with
    `CUTIE_E2E_OPENCODE_KEY_VAR` and the provider key it names;
    `CODEX_API_KEY` with `CUTIE_E2E_CODEX_MODEL`. A client missing any of
    its variables is skipped.
  - Locally: `make test-clients ENV_FILE=<path to a .env with those>`.
    Each run spends real money or plan usage, so keep runs few.
  - Model ids and provider key names live only in those variables; never
    commit one.
- **Do not run benchmarks routinely**: not to verify ordinary changes, and
  not in CI. Run `make bench` only when a change touches the hot path
  (engine apply/commit, claim, the store commit path, or the HTTP/MCP
  request path), or when asked. Compare before and after with benchstat:
  `make bench BENCH=Claim BENCHFLAGS=-count=10 > old.txt` on the base
  commit, the same into `new.txt` on the branch, then
  `go run golang.org/x/perf/cmd/benchstat@v0.0.0-20260813145340-fd4a688df892 old.txt new.txt`.
  The baseline is in `docs/design.md` §12 ("Benchmarks").
- **Search relevance: `make eval-search`**, on demand and never in CI. Run it
  when a change affects what search finds or its order: the query text
  handling, the FTS schema or tokenizer, ranking, or the `text`
  description agents read. It reports deltas against
  `eval/search/baseline.json`. Tune on the haiku cases and judge on sonnet.
  Record a new baseline (`EVALFLAGS=-update`) only when the change is
  meant to move the numbers, in the same branch. See `docs/design.md` §12
  ("Search eval").
- Keep scratch data out of the repo: `.cutie/` (local boards, `make run`/`make dev`
  workspaces) and `bin/` are gitignored; put
  throwaway workspaces in a temp dir.

## Landing changes

- **Never merge to `main` locally or push to `main` directly.** Work on a
  branch, push it to `origin` (GitHub), and open a pull request
  (`gh pr create`). Merge only once CI passes.
- CI (`.github/workflows/`) runs gofmt, `make vet`, `make test` and the UI
  smoke suite on pull requests and pushes to main, plus storybook, the
  site, the `:edge` image to GHCR on pushes to main, and the post-merge
  `qt done`. Releases are on demand: a `vX.Y.Z` tag runs `release.yml`
  (GoReleaser). Run the same
  checks locally first; CI is the gate, not the first test.

## Conventions

- Errors are `{"error":{"code","message","hint"}}`; codes include
  `version_conflict`, `unauthorized`, `forbidden`, `cursor_reset`. Writes use
  `if_version` for compare-and-set.
- Responses are terse by default (agents pay per token); add fields only
  behind `fields=`.
- Routes live in the `[]route` table in `internal/api/routes.go`, which
  registers handlers, enforces `Scope` (zero = read) and generates the
  OpenAPI spec. A new route or wire type needs `make openapi` and a call in
  `TestOpenAPIConformance`; a new admin route also goes in the pinned list
  in `TestOpenAPIScopes`. Use named types for bodies, never `map[string]any`.
- Update `docs/design.md` (§12 or the relevant section), the README and the user
  docs (`site/src/content/docs/docs/`) when behaviour or operations change.
