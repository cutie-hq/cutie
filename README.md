# cutie

A hosted, headless ticketing service for teams of agents: atomic claims with
leases, dependency-driven readiness, watch-with-cursor, batch transactions,
and terse responses. **Simplicity and speed are the product.** One Go binary
(`qt`) is the CLI, the server (`qt serve`) and the admin tool (`qt admin`); a
SvelteKit admin UI is embedded in it. It also runs with no server at all, as a
local board next to a repo. Design: [`docs/design.md`](docs/design.md).

The app is called cutie; `qt` is only the short name of its binary, so the
commands you type are `qt ...` and everything else (env vars, headers,
directories, the MCP server) says cutie. Env vars are `CUTIE_*`: the Qt
toolkit owns `QT_*`.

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
   differentiator.** Linear is already fast for humans. What no incumbent has:
   atomic `claim_next` with leases, compare-and-set writes, batch transactions
   with temp ids, watch-with-cursor, and token-cheap responses.

### Principles: test every change against these

- **One call per agent intent.** If a common workflow takes several calls
  (find → read → claim → confirm), add or reshape an operation rather than
  documenting the sequence. `complete` returns what it unblocked; CAS failures
  return the current state, so no re-read is needed.
- **Terse by default.** The default ticket read is about 100 bytes, against a
  target of under 300 tokens. New fields go behind `fields=`. Never echo
  request data, and never send nulls or empty values.
- **Dependencies must drive behaviour, not document intent.** Agents ignore
  Jira's blocked-by links because nothing rewards keeping them. Here
  `claim_next` refuses blocked work, `ready` is computed, cycles are rejected
  at write time with the loop named, and `get_plan` returns parallel waves.
- **Keep the ticket small.** The fields are title, body, status, assignee,
  priority, labels, parent, depends_on, links and meta. Extensibility comes
  from `key:value` labels and `meta`, never from a custom-field engine.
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
- **Network distance is the latency floor.** Co-locate with the agents rather
  than with the humans.
- **Measure p99, not averages.** Jira's problem is the 2-second tail.
  Targets: server p99 under 2 ms, same-region round trip p99 under 5 ms,
  1 tool call to pick up and start a ticket.
- **The API is the product.** The web UI is an admin view over the same API
  and stream. It must not grow semantics the API lacks.

Non-goals: custom-field engines, workflow designers, plugin systems,
fine-grained permissions, cross-workspace dependencies, and being a
human-first product.

## Build & test

Requires Go 1.26+ and a C compiler (CGO for `mattn/go-sqlite3`; FTS5 is
enabled with the `sqlite_fts5` build tag, which the Makefile sets). The web UI
needs Node 22.

```sh
./setup-worktree.sh  # once per fresh checkout or worktree: installs web/ dependencies (safe to re-run)
make build     # bin/qt (CLI + server + admin), bin/qtload, bin/qtchaos, bin/qtsim, bin/qteval
make test      # go test -race ./...
make test-web  # Playwright smoke suite for the web UI (web/e2e; needs Node 22, and once: cd web && npx playwright install chromium)
make release   # make web + make build: a qt binary with the web UI inside (needs Node 22)
make run       # build, then serve a throwaway workspace (.cutie/run) and print its URL and an admin token
```

`make test` skips the S3 blob store suite unless `CUTIE_TEST_S3_ENDPOINT` names
an S3-compatible server (CI runs it against a SeaweedFS sidecar). To run it
locally, with no config (SeaweedFS's S3 API is open then, so any key works):

```sh
podman run -d --rm --name cutie-seaweed -p 127.0.0.1:8333:8333 chrislusf/seaweedfs:4.52 mini -dir=/data -ip=127.0.0.1 -ip.bind=0.0.0.0 -master.telemetry=false
export CUTIE_TEST_S3_ENDPOINT=http://127.0.0.1:8333 CUTIE_TEST_S3_KEY=cutie-test CUTIE_TEST_S3_SECRET=cutie-test
make test   # CUTIE_TEST_S3_REQUIRE=1 makes an unreachable endpoint fail instead of skip
```

## Local board (no server, no login)

```sh
qt init                  # .cutie/ next to the repo's .git (asks first; --yes, --path, --name, --prefix for scripts)
qt new "Token store"     # T-1
qt claim                 # leases the next ready ticket, as $USER (--as / CUTIE_AS for agents)
qt mcp setup             # agents: registers `qt mcp` (MCP over stdio, same board) in Claude Code / OpenCode / Codex
```

`qt init` creates `.cutie/db` with the default statuses and one project (Main,
prefix T), and adds `.cutie/` to the `.gitignore` next to it unless git
already ignores all of its files. Every
`qt` command run anywhere in the repo, or in any of
its linked worktrees, finds the main checkout's `.cutie/db`. Every local file
cutie keeps lives in `.cutie/`.

The first command starts a small daemon (`qt serve --db`) that serves the
board on a Unix socket next to it (`.cutie/db.sock`, mode 0600; its lock is
`.cutie/db.lock`, its log `.cutie/db.log`, and attachment bytes go in
`.cutie/blobs/`). When that socket path is too long for a Unix socket, the
socket goes in `/run/user/<uid>/cutie-<uid>/` (else `~/.cache/cutie-<uid>/`)
instead — chosen without reading the environment, so an agent harness that
starts `qt mcp` with a scrubbed one reaches the same daemon as your shell.
If that path is too long as well (no `/run/user/<uid>` of your own and a long
HOME), `qt` stops with an error naming the path and the fixes.
Every `qt` process and `qt mcp`
session goes through it, so claims stay atomic across processes. It needs no
token: the socket's file mode is the boundary, every caller is an admin, and
`--as` / `CUTIE_AS` (default `$USER`) names who holds a lease or writes a
comment. It exits after 15 idle minutes (`CUTIE_DAEMON_IDLE`) and the next
command starts it again; a `qt` of another version replaces it, so keep one
`qt` on your PATH. It also exits within about 2 s when its board is deleted
or replaced (`rm -rf .cutie`, a new `qt init`), so it never serves a stale
board. A `qt init` that fails removes what it created, so it can be retried.
`qt admin verify` (no workspace) checks the local board.

### Which board qt uses

First match wins:

1. `--global`: the server login (`qt auth login`), even inside a repo with a `.cutie/db`;
2. `CUTIE_URL`/`CUTIE_TOKEN` (a server) or `CUTIE_DB` (a local board);
3. a `.cutie/db` found from the working directory up to the repo's top, then in the main checkout (a `.cutie/` that holds a board's other files, such as `db.lock` or `blobs/`, but no `db` is an error: run `qt init` or remove it);
4. the login, with the repo's project (`qt config set project`) or the login's default project (a local board ignores both: they are for the login's server);
5. nothing: in a terminal qt offers to create a local board; otherwise it says to run `qt init`.

`qt config show` prints what it resolved and why. A project is never
required: the repo's (or login's) project is the default for `qt new` and
`qt batch` creates, and filters `qt claim`, `qt ls` and `qt watch`; `--project` overrides it and
`--all-projects` widens it. A local board reads nothing from the global
config, so it has no default project; `qt init --prefix CRM` picks its ticket
prefix. On a branch named after a ticket
(`t-65-pinnable-labels`), `qt get`, `claim`, `done`, `advance`, `release`,
`heartbeat` and `comment` take that ticket when no id is given (`qt claim
--next` claims the next one instead).

## Run a server

```sh
bin/qt admin workspace add acme
bin/qt admin token add acme root --scope admin         # prints the token once
bin/qt serve --addr :8080                               # metrics on 127.0.0.1:9090 (--pprof adds /debug/pprof)
```

Log the CLI in once (`~/.config/cutie/config.json`, mode 0600; `CUTIE_URL` and
`CUTIE_TOKEN` still override it), and map a repo to a project if you like. The
mapping lives in your config, not the repo, and every clone and worktree of
the repo (same origin) shares it:

```sh
qt auth login            # prompts for the URL, then signs in through the browser: approve the code it shows
qt auth login --url https://cutie.example.com --project AUTH --no-browser   # print the link instead of opening it
qt auth login --url https://cutie.example.com --token-stdin --project AUTH < token-file   # a token instead (CI, servers without OIDC)
qt auth login --url https://cutie.example.com --project ''   # signing in again keeps the default project; '' clears it
qt auth status           # URL, principal, workspace, scope, project, token masked (cutie_abcd…wxyz)
qt config set project AUTH   # this repo's default project
qt auth logout           # forgets the login (doesn't revoke the token)
```

On a server with [OIDC sign-in](#sign-in-with-an-identity-provider-oidc),
`qt auth login` prints a link and a code (and opens the link on a desktop);
you approve it in the web UI, signed in through the identity provider, and
the CLI saves a token of its own: named for the machine (`ann@laptop qt-cli`), acting as you, write
access unless you pick otherwise (admins can choose admin). It shows up in
Settings → Agent tokens, where revoking it signs the CLI out; it also stops
working after 90 days unused, and signing in again from the same machine
replaces it. A server without OIDC has no browser sign-in: in a terminal,
`qt auth login` asks for a token instead (`--device` refuses to); without
one, pass `--token-stdin`.

A ticket belongs to a project, which owns its id prefix (AUTH in AUTH-12)
and numbers its tickets. A new workspace has none and there is no default
prefix, so an admin creates the first project (or several), here or in the
web UI's Settings:

```sh
qt project add AUTH "Auth service"    # admin; qt project ls lists them
qt new "Token store" -l area:auth     # AUTH-1 (with several projects: --project AUTH)
qt new "Session API" -l area:auth -d AUTH-1
qt claim                 # leases AUTH-1; it stays in todo (the lease shows it's taken)
qt claim AUTH-2          # hand-pick: leases every id named, or none and says why ("blocked by AUTH-1"; still exits 0)
qt done AUTH-1           # → "AUTH-1 → done (v2)" then "unblocked: AUTH-2"
qt claim AUTH-2          # ...work it, then:
qt advance AUTH-2 --to in_review   # hand off to a named stage (default: the next one)
qt advance AUTH-2 --to in_progress --hold   # move it and keep your lease (you must hold it)
qt done --merged         # post-merge CI: every ticket HEAD's merge brings in; --merged=A..B for a push (see Complete tickets on merge)
qt comment AUTH-2 "found it"   # short for qt comment add; qt comment rm AUTH-2 N deletes one (yours, or any as admin)
qt edit AUTH-2 --add-link mr=https://git.example.com/g/r/-/merge_requests/7   # a link is a ticket (relates=AUTH-1) or a URL; mr = its merge request
qt rm AUTH-9             # admin: permanently delete a ticket (prompts; prefer cancelling)
qt plan AUTH-1 ; qt ls --ready ; qt watch
qt claim --project OPS ; qt ls --project OPS ; qt watch --project OPS   # one project's tickets
qt watch --ids AUTH-2 --types comment.added --exclude-actor me --once --timeout 14m
                         # wait for someone else's comment; prints "(next: --since N)" to resume
qt watch --ids AUTH-2 --hold --types comment.added --once
                         # the same, renewing your lease on AUTH-2 meanwhile (never claims); exit 3 if it's lost
qt watch --until AUTH-2 --timeout 1h   # exit 0 once AUTH-2 is done or cancelled (AUTH-2:in_review for a status)
qt watch --label area:auth             # only tickets with the label (key:* and prefix* too)
```

`qt --help` lists the commands in five groups: ticket work (the commands
above, kept short for agents), ticket parts, workspace, setup and server.
Outside ticket work a command is a noun, then a verb: `qt attachment ls`,
`qt label ls`, `qt workspace show`, `qt admin token add`.

Every command prints terse text (a ticket as a header line plus what is
set, a write as one line saying what happened); `--json` prints the
server's JSON response instead. The output is the same whether or not
stdout is a terminal.

A ticket's body holds up to 512 KiB (UTF-8) and a comment up to 64 KiB;
a larger write is refused as `invalid` (link to large logs or files
instead). Bodies written under the earlier 1 MiB limit still load.

Files attach to tickets (up to 100 MiB each), stored in the blob store (see
Deploy):

```sh
qt attachment add AUTH-2 crash.log    # → "attached crash.log to AUTH-2 (attachment 1)"; --name, --type; - reads stdin (with --name)
qt attachment ls AUTH-2               # lists them: #1 crash.log (5.2 KiB, text/x-log) agent-1 ... (qt get -f +attachments too)
qt attachment get AUTH-2 1 | tail     # download to stdout, or -o FILE
qt attachment rm AUTH-2 1             # remove it and delete its file (write; prompts, -y skips)
curl -T shot.png -H "Authorization: Bearer $CUTIE_TOKEN" "$CUTIE_URL/v1/tickets/AUTH-2/attachments?name=shot.png"
```

Over MCP, `attach_file` returns a signed URL that `curl -T <file> <url>`
uploads to without a token (single-use, 10 minutes), and `get_attachment`
one to download from. On a local board they return the `qt` command to run
instead. Every upload stores its own copy of the bytes (no dedupe), and
removing an attachment, or deleting its ticket, deletes them. Backups
(`--backup-dir`) carry attachment metadata only, so
restoring a backup taken before a removal brings the attachment back
without its bytes (its download is a 404). To invalidate every outstanding signed URL,
delete the signing key (`DELETE FROM keys` in `system.db`); a new one is
made on next use.

With one project a bare number (`qt get 12`) is enough; with several, ids
need their prefix. Dependencies, parents and links may cross projects, and
`claim_next` waits on them like any other. Data from before projects is not
migrated: wipe such a workspace rather than upgrade it.

MCP (streamable HTTP) is served at `/mcp` with the same bearer token.
`qt mcp` serves it over stdio instead, with whatever board `qt` resolves in
the agent's working directory (a local board, or the login's server with the
repo's project as the session's default):

```sh
qt mcp setup claude      # or opencode, codex; no name: every supported client on PATH
qt mcp setup --as w1     # in a local-board repo: its own lease identity
qt mcp setup --dry-run   # show the change only
```

`qt mcp setup` registers a `cutie` server running `qt mcp`. Where
it goes depends on where you run it:

- **In a repo with a local board** (`qt init`), it writes that repo's entry,
  with no sign-in, so sessions elsewhere never start a server with no
  board behind it.
- **Anywhere else**, it signs in first (`qt auth login`: it asks for the
  server's URL, then one browser approval) unless there is a working login,
  and writes the user-level entry, which serves every repo. One sign-in
  serves the CLI and MCP.

`--scope local|project|user` picks one instead:

| Client | `local` (local board's default) | `project` (for a team to commit) | `user` (default elsewhere) |
|---|---|---|---|
| Claude Code | `claude mcp add-json --scope local`: private, filed under the main checkout, so the repo's worktrees share it | `--scope project` (`.mcp.json` at the repo's top) | `--scope user` (`~/.claude.json`) |
| OpenCode | `opencode mcp add` (`opencode.json` at the repo's top) | the same | `opencode mcp add --global` (`~/.config/opencode/opencode.json`) |
| Codex | `codex mcp add` with `CODEX_HOME` set to the repo's `.codex` (`.codex/config.toml` at the repo's top) | the same | `codex mcp add` (`$CODEX_HOME/config.toml`, default `~/.codex/config.toml`) |

OpenCode and Codex have no private per-repo config, so their repo entry is
a file that a new worktree only gets once it's committed (or run `qt mcp
setup` in each worktree). Codex reads a repo's `.codex/config.toml` only in
a project it trusts, and starts MCP servers with only `HOME`, `PATH` and a
few basics: `CUTIE_*` variables or a non-default `XDG_CONFIG_HOME` in your
shell don't reach `qt mcp` (setup says so; sign in with `qt auth login`, or
set them with `-e` in a repo's entry). A repo's entry has the same name as the user one, so it
overrides it with nothing duplicated (`--as`, `-e KEY=VALUE` add what that
repo needs). For OpenCode, setup also sets `experimental.mcp_skills:
true` in the repo's `opencode.json` (committed, so clones get it too):
release builds load a server's skills only with that experiment on. One
set to `false` yourself is left alone, with a line saying the skills stay
off. A user-level setup never edits your global opencode config: until
the flag goes GA (default on in releases — it merged 2026-11-25 and
releases are about weekly, so the window is likely brief), a user-scope
setup loads the board's tools but not its skills; set
`experimental.mcp_skills: true` yourself in your own opencode.json to
turn them on. Claude Code asks once to approve
a project's `.mcp.json`
servers. An existing
`cutie` entry, such as a URL with a pasted token, is replaced, with
the change shown and tokens masked. Entries with other names are never
touched. If `qt mcp` starts without a board or login it exits with one line
on stderr saying to run `qt auth login` (or `qt init`).

Without qt, point a client at `/mcp` directly:

```sh
claude mcp add --transport http cutie http://localhost:8080/mcp \
  --header "Authorization: Bearer $CUTIE_TOKEN"
```

An `X-Cutie-Project: <prefix>` header on every MCP request (`/mcp` is stateless)
makes that project the default for `create_ticket`, `batch` creates, `claim_next`
and `query_tickets` (`project: "*"` means every project); `qt mcp` sends the
repo's project.

#### Connect a URL-only client (claude.ai)

Clients that take only a URL, such as claude.ai custom connectors, connect
through the MCP authorization flow, with cutie as the authorization server. Add
`https://cutie.example.com/mcp` as the connector's URL and leave the OAuth client
fields empty, then click Connect. The browser opens cutie's approve page (signed
out, it goes through sign-in first). Approving takes a sign-in through the
identity provider: a server without OIDC offers this flow only with
`--insecure-token-minting` (see Agent tokens below); otherwise give the client
a token from `qt admin token add`. The page shows the app's name and where
approving sends the access; choose the access (write by default) and Approve.
Nothing is pasted into the client.

The app gets an ordinary token that acts as you, named after it (e.g.
`Claude (claude.ai)`). It appears in Settings → Agent tokens, and stops
working after 90 days unused. Revoking it disconnects the app, which asks to
connect again. There are no refresh tokens. qt must be reachable over https from where the client runs
(Anthropic's servers, for claude.ai). Command-launched clients are simpler
with `qt mcp setup`.

### Complete tickets on merge (CI)

Run `qt done --merged` in a job on your default branch, after merges, and a
ticket reaches done when its code lands rather than when its merge request
opens, so dependents unblock only once the code they need is merged. The rule
lives in your CI config: the server has no inbound webhooks.

`--merged[=rev]` (default `HEAD`) reads the commit's subject line:

1. A merge commit names the merged branch: GitLab `Merge branch 't-12-x' into
   'main'`, GitHub `Merge pull request #3 from owner/t-12-x` → T-12 (the same
   branch naming as everywhere else in `qt`). It also brings in **the ticket
   ids in parentheses in the subjects of the commits it merges**
   (`git log <rev>^1..<rev>^2`), so an MR that carries several tickets
   completes them all. Commits already on main are never read, even when
   main was merged into the branch.
2. Otherwise (squash or fast-forward), the ticket ids in parentheses in the
   subject: `fix(cli): strip the path (T-12)`, `(T-12, T-13)`.

Bodies are never read, since squash bodies mention other tickets. The
convention: a `(T-12)` in a commit subject says the commit belongs to T-12,
and merging it finishes T-12. To mention a ticket a commit doesn't finish,
leave out the parentheses (`prep for T-12`). Each id completes once, and
stderr names where each came from (the merged branch, or a commit's hash).

`--merged=<from>..<to>` reads every merge a push brings in: each commit
along `<to>`'s first parents after `<from>`, as above, never reading what
was already on the branch at `<from>`. An empty or all-zero `<from>` (CI's
previous tip on a branch's first push or a manual run) reads `<to>` alone,
and an empty `<to>` is `HEAD`. A range needs the history back to `<from>`:
a `<from>` the clone doesn't have is an error. A shallow clone reads a
merge's subject only (with a note when the clone holds the merge's parents;
at depth 1 it can't tell the commit is a merge).

No ticket in the commit, or an id the board doesn't have, is a note and exit
0: a merge never fails the pipeline over it. A rerun is a no-op. `qt advance
--merged --to <status>` moves the ticket to a named status instead (`--to` is
required, so a retried job doesn't advance it twice). It is
always explicit, never a fallback: `qt done` with no id on `main` doesn't
guess. Name an earlier commit as `--merged=HEAD~1` (with `=`; a separate word
is read as a ticket id and refused).

Run the job independently of the rest of the pipeline (`needs: []` on
GitLab; its own workflow on GitHub): the merge is the fact, whatever tests,
builds or deploys do on main. A merge no pipeline ran for (`[skip ci]`, a
cancelled pipeline) isn't caught. Retrying the pipeline on main completes
the tip, and `qt done --merged=<from>..<to>` by hand covers the rest.

The job authenticates with `CUTIE_URL` and `CUTIE_TOKEN` (a `write` token, kept as
a masked CI secret), and needs `qt` on its `PATH` (build it as in *Build &
test*):

```yaml
# .gitlab-ci.yml
ticket-done:
  stage: .post
  needs: []                     # run whatever the other jobs do
  variables: { GIT_DEPTH: "0" } # the range needs the history
  rules: [{ if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH }]
  script: qt done --merged="$CI_COMMIT_BEFORE_SHA..$CI_COMMIT_SHA"
```

```yaml
# .github/workflows/ticket-done.yml
on:
  push:
    branches: [main]
jobs:
  ticket-done:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with: { fetch-depth: 0 }
      - run: qt done --merged="$BEFORE..$GITHUB_SHA"
        env:
          BEFORE: ${{ github.event.before }}
          CUTIE_URL: ${{ vars.CUTIE_URL }}
          CUTIE_TOKEN: ${{ secrets.CUTIE_TOKEN }}
```

The `commander` skill pairs with this: turn on its *Complete on merge* team
rule (in `.claude/cutie.md`, see *Agent skills*) and close-out leaves each ticket in the status of its last stage,
unleased, instead of completing it, for this job to complete on merge.

### Outbound webhooks

A workspace admin can register a URL that receives the board's events as
they commit, for systems that can't hold a watch stream open (CI bots,
Slack bridges, deploy tools). A hook publishes the event stream over
another transport: it carries facts, never rules. Any "when X happens, do
Y" logic lives in the receiver.

```sh
curl -s -X POST "$CUTIE_URL/v1/hooks" -H "Authorization: Bearer $CUTIE_TOKEN" \
  -d '{"url":"https://ci.example.com/qt","filter":{"types":["ticket"],"project":"T"}}'
# → {"id":"h_…","dest":"https://ci.example.com","state":"enabled","cursor":42,…,"secret":"cutiewh_…"}
```

- **Body:** `{"events":[…],"cursor":N}`, with events as `/v1/changes`
  returns them, in commit order, matching events only, and one request in
  flight per hook. `cursor` is the last seq read, matched or not.
- **Filter:** the watch filter. `types` takes prefixes (`ticket`, `lease`,
  `comment.added`); `ids`, `project` and `exclude_actors` work as on
  `/v1/watch`. With no filter the hook gets every event, including the
  `hook.*` events that record hook configuration.
- **Delivery is at least once.** The cursor advances after a 2xx and is
  saved about once a second, so a crash re-sends at most the last second of
  batches. Dedupe on `seq`.
- **Signature:** `X-Cutie-Signature: sha256=<hex HMAC-SHA256(secret,
  X-Cutie-Timestamp + "." + body)>`. `X-Cutie-Timestamp` is unix seconds; reject
  old ones to stop replays. `X-Cutie-Hook` names the hook.

  ```python
  expected = "sha256=" + hmac.new(secret, ts.encode() + b"." + body, hashlib.sha256).hexdigest()
  ok = hmac.compare_digest(expected, request.headers["X-Cutie-Signature"])
  ```
- **Failures** (non-2xx, timeout after 10 s, a redirect) retry with backoff
  from the same cursor. After 15 minutes of failure the hook goes `failing`
  and pauses. `GET /v1/hooks` shows its `lag` and `last_error`.
  `PATCH /v1/hooks/{id} {"enabled":true}` resumes and delivers the backlog;
  `POST /v1/hooks/{id}/reset` skips to the head and reports the skipped
  range.
- **Hook URLs are refused** if they resolve to loopback, private,
  link-local or CGNAT addresses, checked again on every connection. Start
  the server with `--hooks-allow-private` (`CUTIE_HOOKS_ALLOW_PRIVATE=1`) to
  reach a receiver on your LAN, such as a self-hosted GitLab. Local boards
  (`qt init`) deliver too, from their daemon, and allow localhost.
- **The URL and secret are never in the event log.** The log records who
  created, changed, rotated or deleted a hook, and the destination's
  origin. `GET /v1/hooks` never shows them either; rotate the secret with
  `POST /v1/hooks/{id}/secret`.
- **Restores:** restore a workspace by replacing its `.db` with a `qt admin
  backup` copy, and keep the current `<id>.db.hooks` file beside it. That
  sidecar records what each hook last delivered. After a restore the log
  reuses seqs the receiver has already seen, so the hook goes `failing`
  with `cursor_reset` instead of sending them. Then either reset it, or
  re-enable it once the receiver has forgotten seqs above the hook's
  cursor.
  - A restore that copies the whole data directory, such as a filesystem
    or volume snapshot, also restores the old `.hooks` file, so the rewind
    goes undetected.

### Agent skills

cutie ships agent skills (Agent Skills format: a `SKILL.md` plus
helper files) that teach agents how your team uses cutie. The MCP
server serves them (the MCP Skills extension, protocol 2026-07-28), so a host
that supports it loads them straight from `/mcp` or `qt mcp`, with nothing to
install or upgrade. A host names each one `<server>:<skill>`: with the server
added as `cutie`, Claude Code shows `cutie:commander`, which
you can run as `/cutie:commander T-4` or ask for in words.

**Where they load.** Claude Code 2.1.332+ in an interactive terminal (incl.
JetBrains) and in the Desktop app's Code tab, claude.ai, and VS Code Copilot
Agent Host sessions, and OpenCode 2.4.2+ with `experimental.mcp_skills` on
(a project-scope `qt mcp setup` sets it; after a user-scope one, set it
yourself: see `qt mcp setup` above). Codex (0.174) doesn't list them, but
reads one when asked for it as an MCP resource (`skill://commander/SKILL.md`
from the cutie server): commander's Codex workers are briefed that way.
**Not** yet in `claude -p`, the Agent SDK, cloud sessions, Claude Code on
Bedrock, Vertex or a custom base URL, Cursor or Gemini. Those clients get
the tools but no skills until they support the extension. Claude Code also needs feature flag fetching on: with
`DO_NOT_TRACK` or `DISABLE_TELEMETRY` set (in the shell or a settings `env`),
it shows the tools but no skills, and `/status` has a *Features* row naming
the variable.

| Skill | What it does |
|---|---|
| `skill` | Day-to-day use: claim, work, hand off, plan work as tickets. |
| `commander` | Drives tickets through the board's stages with worker agents (one worktree per ticket, plan gates, explicit hand-offs, merge requests). Hand-picked tickets have their plans reviewed by the human; with `auto`, from a list or the ready queue, it decides routine gates itself and escalates only what needs a human. Either way, it lists its calls in the merge request. Workers are Claude Code, OpenCode or Codex agents, run through a pluggable backend: [Herdr](https://herdr.dev) today, more to come. |
| `review` | One read-only review pass over a diff, findings ranked 🔴🟠🟡🔵. |
| `review-loop` | Review → fix → re-review until clean, then files pre-existing defects as linked tickets and hands the ticket on. |
| `qa` | Adversarial QA: probes the running app, fixes what the change broke, hands the ticket on. |
| `pair` | Pairs with a human on a ticket in the live app: they steer, the agent makes the changes, then hands the ticket on built (to review) or decided (back to the queue). |
| `setup` | Sets the skills up for a repo and a machine: drafts `.claude/cutie.md`, installs `commander`'s scripts. |

The stage skills work on their own or under `commander`. Commander reads
its pipeline from the board (`describe_workspace`), so a board with other
columns needs no edits. The backend is each person's own: commander detects
it per session (Herdr when `HERDR_ENV=1`), so teammates can use different
ones.

**Setting up.** Run the `setup` skill once per repo and once per machine.

- **`.claude/cutie.md`** holds the team's choices, read by the skills
  over their defaults. It sits at the repo root, and you commit it. Its *Team
  rules* table overrides `commander`'s rows of the same name: which status
  runs which skill, when QA runs, the Active column, complete on merge, the
  worktree setup command, the merge request convention, and the models per
  worker. Its *Labels* section adds to the `skill` skill's label conventions
  (e.g. which project this repo uses). `setup` drafts the file from your
  board and the repo's CLAUDE.md and confirms it with you. Edit the file by
  hand any time; that never changes what the server serves.
- **`commander`'s scripts** (`watch.sh`, `backends/herdr-phase-done.sh`)
  have to be on disk to run, so `setup` writes them to
  `${XDG_DATA_HOME:-~/.local/share}/cutie/commander/` and verifies
  each against the skill's `scripts.sha256`. Commander checks that copy once
  per session and asks you to rerun `setup` when it is missing or stale,
  for example after a server upgrade. The scripts are product code, not
  settings: a local edit reads as stale and `setup` overwrites it, so
  changes go upstream in `skills/commander/`.

A skill's files change only when the server's do. A host that asks before
loading a skill (Claude Code outside auto mode) asks again for a new version.

The HTTP API is described by an OpenAPI 3.1 document generated from the
code: `GET /v1/openapi.json`, also committed as
[`docs/openapi.json`](docs/openapi.json). After changing a route or a
request/response type, run `make openapi` (it also regenerates the web UI's
TypeScript types); `make test` fails while the committed spec is stale.

`GET /v1/labels` lists labels with usage counts; narrow it with repeatable
`in` / `not_in` patterns (an exact name, `key:*`, or a trailing `*` prefix),
e.g. `/v1/labels?in=sprint:*&not_in=sprint:old`. `not_in` wins on overlap.
Over MCP, `list_labels(in, not_in)` does the same.

## Web UI

A board, list and graph view of a workspace, live over a WebSocket. The
left rail picks the project in view (or all of them); the graph draws
another project's tickets that one depends on, or that depend on it, as
dashed stub cards. While the search box or a filter is active, a
collapsed lane's rail shows how many of its tickets match (0 included)
instead of the lane total, so a hit hiding in Done is visible; expanded
lanes show "N of M". Epics
(tickets with children) show their progress on the board, and the ticket
panel shows the parent chain and an epic's plan in `get_plan`'s waves. The
graph draws tickets as cards, dependencies as arrows and epics as nested
trays; hover a card to trace what it waits on and what waits on it. `qt serve`
hosts it at `/` when the binary was built with `make web` (or `make release`;
the Docker image always includes it). Open it and sign in through your
identity provider (when the server has one, below) or with a token: either
way the server starts a session and the browser holds only its id, in an
HttpOnly cookie. A `read` scope gives a view-only board; changing projects
and statuses, and deleting tickets or other people's comments (each behind a
confirm), needs `admin`. A `write` scope can delete its own comments.

Settings → **Agent tokens** is where anyone mints tokens for their agents,
CLIs and scripts: at most their own scope, shown once, and acting as them
(so their agents' work shows up under their name). Each person lists and
revokes their own (revoking a token revokes only that token); admins see
everyone's, revoke any, and can mint a service token that acts as another
principal (`ci-bot`). **Rotate** is how to replace a token, routinely or
after a leak (`POST /v1/tokens/{id}/rotate`, or
`qt admin token rotate <workspace> <id>` on the server). In one step it
issues a new secret for the same principal, owner and scope, shows it once
with a new id, and kills the old one; nothing about the principal changes.
Don't revoke and then re-mint a service principal's token: in between the
principal has no credential, so it leaves the workspace (its open tickets
unassigned). Device sign-in tokens are replaced by `qt auth login`, not
rotated. Admins also get **People** (who may sign in), **Sessions** (end
another browser's session; it is signed out at once), **CI jobs** (which CI
jobs may sign in, and as whom) and **Webhooks** (add, pause and resume,
rotate the signing secret).

**On a phone** (below 768 px wide) the UI switches to a phone layout:
- the board shows one status at a time (swipe between them), and long-press
  or "Move to…" replaces drag;
- a ticket opens as a bottom sheet;
- the graph lists one epic's tickets in waves;
- Settings is a list of sections, each its own screen.

Desktop is unchanged.

**Tokens never create tokens.** Minting and rotating tokens, and approving a
device or MCP sign-in, take a browser signed in through the identity
provider; on the server, `qt admin token add|rotate` always works. A token,
or a browser signed in with one, is refused (`forbidden`), and Agent tokens
says so instead of offering Mint and Rotate. So a leaked token can never
produce another credential. A server without OIDC, where people sign in with
tokens, can accept the risk instead:

```sh
bin/qt serve --insecure-token-minting   # or CUTIE_INSECURE_TOKEN_MINTING=1; logged as INSECURE at startup
```

With it, a token or a token sign-in mints, rotates and approves as an SSO
sign-in would. **What that accepts:** a leaked token can mint tokens that
outlive its own revocation, until its owner's tokens are revoked. A token made
this way is owned by the minting token's owner (its principal when it has
none, as for a `qt admin` token), so after a leak revoke everything that owner
owns, or remove them as a member. A CI job's token never mints. Tokens minted
with a token before this rule keep working after an upgrade but no longer die
with the token that minted them; an admin lists them in Agent tokens → All
(or `qt admin token ls`) and revokes any not wanted.

**Members.** A workspace's members are the principals that can be
assigned: everyone invited, every service principal an admin mints a token
for, and anyone whose token writes. Membership lives in the workspace's
event log (`member.added` / `member.removed`). A person stays a member
until removed: revoking their tokens removes nobody. A service principal
(no invite) leaves when a revoke takes its last credential: its last token
or its last CI trust policy. It is removed as `qt member rm` would remove it, open tickets
unassigned. Revoking your own token never removes you. To hand a service
principal's open tickets to someone, remove it with `--to`. To replace a
credential, rotate it.

```sh
qt member ls [--all]       # GET /v1/people: members (--all: former ones too)
qt member add ci-bot       # admin, POST /v1/members: a member with no credentials (or re-add a former one)
qt member rm ci-bot        # admin, DELETE /v1/members/ci-bot
qt member rm ci-bot --to maya  # same, but maya takes over its open tickets ({"transfer_to": "maya"})
```

Removing a member revokes their invite, sessions and every token acting as
them or owned by them, then unassigns their open tickets (or, with
`--to`, reassigns them) and releases their leases. You can't remove yourself or the last admin. A removed
principal's name isn't reused by a new invite; `qt member add` brings the
same person back first. On a local board, whoever writes first joins, and
`qt member add` names a teammate who hasn't acted yet.

**Assigning.** An assignee must be a current member; anyone else is
refused with `unknown_assignee` and a "did you mean" hint. `me` means you
wherever a person is named, and `-` (or an empty value) unassigns. Each
ticket also records its **reporter**, whoever created it (ask for it with
`fields=+reporter`).

```sh
qt new "Fix login" --assignee me
qt ls --assignee me
qt ls --assignee me,-      # mine or unassigned (any of a comma list)
qt ls --reporter me        # what you filed
```

### Sign in with an identity provider (OIDC)

Give `qt serve` an OpenID Connect provider and people sign in with it
instead of pasting tokens. Only such a sign-in mints tokens in the web UI
(see Agent tokens); without these settings, tokens come from
`qt admin token add` (or `--insecure-token-minting`).

```sh
export CUTIE_OIDC_CLIENT_SECRET=...          # environment only, never a flag
bin/qt serve --oidc-issuer https://gitlab.example.com --oidc-client-id <application id> --oidc-name GitLab
# or CUTIE_OIDC_ISSUER / CUTIE_OIDC_CLIENT_ID / CUTIE_OIDC_NAME
```

- **The button** reads "Sign in with <oidc-name>". A name the sign-in page
  recognises (case-insensitive: GitLab, Google, Microsoft or Entra ID, Okta,
  Auth0, Keycloak, authentik) gets that provider's branded button, built from
  its official brand assets (`web/src/lib/auth/brands/SOURCES.md`). Any
  other name gets a generic one. This is cosmetic only: any OIDC issuer works.
- **Register qt with the provider** as a confidential OAuth application with
  the scopes `openid`, `email` and `profile`, and the redirect URI
  `https://<qt host>/v1/auth/oidc/callback` (qt builds it from the request's
  `Host` and `X-Forwarded-Proto`, so behind a proxy keep both). On GitLab:
  Admin Area → Applications (instance-wide; tick *Trusted* to skip the
  consent screen) or User Settings → Applications; *Confidential* on. The
  issuer is the provider's base URL with no trailing slash, exactly as its
  `/.well-known/openid-configuration` reports it.
- **Invite people** in Settings → People: an email (as the provider has it,
  verified), the principal they act as, and a scope. Their first sign-in
  links their provider account; later sign-ins match that account even if
  their email changes. Each sign-in also picks up their display name from
  the provider (the `name` claim), shown in the web UI beside their
  principal and returned by `GET /v1/people` and `GET /v1/identities`. Anyone not invited gets a "not invited" page and no
  account. An email can be in one workspace. Removing a person signs them
  out everywhere and revokes every token that acts as them or that they
  minted (see Members below).
- **The first admin** is invited on the server, then signs in through the
  provider; no token is ever pasted:

  ```sh
  bin/qt admin invite add acme you@example.com --scope admin   # principal: the email's local part (--principal to pick one)
  bin/qt admin invite ls acme
  bin/qt admin invite rm acme you@example.com                  # signs them out, revokes their tokens
  ```

  `qt admin` writes the server's `system.db` directly, so it works beside a
  running server (in a container: `docker compose run --rm qt admin invite
  add …`, or `kubectl exec … -- qt admin invite add …`). An invitee joins
  the board's members on their first write; `invite rm` takes away their
  sign-in and tokens, and `qt member rm <principal>` (as an admin) then
  ends their membership.
- The provider is contacted on the first sign-in, not at startup, so qt
  starts while it is down. Try it locally with `make run` and the redirect
  URI `http://127.0.0.1:8080/v1/auth/oidc/callback`.

Development, with hot reload against a real server:

```sh
make dev          # qt serve + bin/qtsim (5,000 tickets on projects PLAT and OPS, six paced agents) + Vite on :5180
                  # CUTIE_DEV_SPEED=5 speeds the agents up; data lives in .cutie/dev
cd web && npm run dev:mock   # the UI alone, on an in-browser simulator (no server)
cd web && npm run storybook  # Storybook on :6006: components and every auth-screen state, network mocked (msw); dev-only
```

Behind a reverse proxy, keep the browser's `Host` header (Caddy does by
default; nginx: `proxy_set_header Host $host`) and allow WebSocket upgrades
on `/v1/ws`.

## CI without stored secrets

A CI job can call qt (for example `qt done --merged` after a merge to the
default branch) with no `CUTIE_TOKEN` secret. GitLab (`id_tokens:`) and GitHub
Actions (`permissions: id-token: write`) give every job a signed OIDC token
naming its project and branch. An admin registers a **trust policy**, and cutie
exchanges a matching job's token for a cutie token that lasts 15 minutes and
acts as the policy's principal (a non-person member such as `gitlab-ci`,
shown as the actor on the events it writes).

**One command, run inside the repo, sets it up:**

```sh
qt ci setup gitlab              # or: qt ci setup github
qt ci setup gitlab --dry-run    # show it all, change nothing
```

It derives the project path and host from the git remote (origin), the
default branch from the remote's HEAD (`--branch` overrides), the issuer
from the host, and the audience from the board `qt` uses here. Then it:

1. registers a policy for exactly the default branch (admin): GitLab
   `project_path:<path>:ref_type:branch:ref:<branch>` with
   `ref_protected=true`, GitHub `repo:<owner>/<repo>:ref:refs/heads/<branch>`,
   acting as `gitlab-ci` / `github-ci` (`--principal`, `--scope`). An
   identical policy is reused and a conflicting one refused. Without admin
   scope it prints the `qt ci policy add` command for an admin.
2. writes the CI config, with no hostname in it: the URL comes from the
   `CUTIE_SERVER_URL` CI variable, and the job stays inert until it's set.
   GitLab: a copy of qt's component as `.gitlab/ci/qt.yml`, included from
   `.gitlab-ci.yml` (appended; the rest of the file is untouched). GitHub:
   a copy of the setup-qt action in `.github/actions/setup-qt` and
   `.github/workflows/qt-done.yml`. A copy that exists and differs is
   refused with a diff, unless `--force`. Run again after upgrading qt to
   pick up a newer copy: in a repo with an older copy it shows the diff,
   and `--force` writes the new one.
3. prints what's left: the `glab variable set` / `gh variable set` command
   for `CUTIE_SERVER_URL` (it never runs them), and committing the files.

On a self-hosted GitLab the server's operator must allow the issuer first
(below); until then `qt ci setup` stops before writing anything and says so.
"Run pipeline" (GitLab) or "Run workflow" (GitHub) on the default branch
retries completion of the tip: a ticket already done stays done.

The job reads every merge a push brings in
(`qt done --merged=<before>..<sha>`) from a full clone, and it waits for no
other job (`needs: []`), so a failing test, build or deploy never skips it.
It runs in the `.post` stage, and GitLab doesn't start a pipeline
whose jobs are all in `.pre` or `.post`. A `.gitlab-ci.yml` that `qt ci setup`
creates therefore runs it in `test`. If no other job of yours runs on the
default branch (on a push, or from "Run pipeline"), add `stage: <one of your
stages>` to the include's `inputs`.

The manual steps it automates, for reference:

```sh
# GitLab: trust main of group/repo. The audience is your cutie server's URL.
qt ci policy add --issuer https://gitlab.com --audience https://cutie.example.com \
  --subject 'project_path:group/repo:ref_type:branch:ref:main' --principal gitlab-ci
# GitHub Actions
qt ci policy add --issuer https://token.actions.githubusercontent.com --audience https://cutie.example.com \
  --subject 'repo:owner/repo:ref:refs/heads/main' --principal github-ci
qt ci policy ls
qt ci policy rm cp_...          # also revokes the tokens exchanged under it
```

- `--subject` is a glob over the token's `sub` claim (`*` matches anything);
  `--claim name=glob` adds more (e.g. GitLab's `ref_protected=true`). The
  scope is `read` or `write` (the default), never admin.
- **The subject must name its namespace literally,** ending at a `/`:
  `project_path:mygroup/*:ref_type:branch:ref:main` or
  `repo:myorg/*:ref:refs/heads/main` is accepted;
  `project_path:*:…`, `project_path:mygroup*…` (also `mygroup-evil`) and
  `repo:*/myrepo:*` are refused. On gitlab.com or GitHub anyone can get a
  signed job token, with any audience they ask for, so the subject alone
  decides who gets in, and `*` crosses `/` and `:`. A wildcard *project*
  inside your own group or org stays allowed: only members create projects
  there, and forks live in the forker's namespace. Otherwise, pin it with a
  literal claim: `--claim namespace_path=mygroup` or `project_path=…`
  (GitLab), `repository_owner=myorg` or `repository=…` (GitHub).
- **Issuers:** `https://gitlab.com` and GitHub Actions are always allowed. A
  self-hosted GitLab must be allowed by whoever runs the server:
  `qt serve --ci-issuer https://gitlab.example.com` (repeatable; env
  `CUTIE_CI_ISSUERS`, comma-separated). The server fetches only the keys of
  issuers that are both allowed and named by a policy.
- **In the job,** `qt` exchanges by itself when `CUTIE_URL` is set and
  `CUTIE_TOKEN` isn't: it uses `CUTIE_ID_TOKEN` (GitLab), or asks GitHub's runner
  for a token with the server's URL as audience (`CUTIE_AUDIENCE` overrides it).
  If one token matches policies in several workspaces, set `CUTIE_WORKSPACE`.
  A refused exchange fails with what didn't match (issuer, audience, subject,
  a claim, expiry). `CUTIE_TOKEN`, when set, still wins.
- CI tokens can't mint tokens or sign in a browser, and aren't listed by
  `GET /v1/tokens`. Removing the principal (`qt member rm gitlab-ci`) removes its
  policies and revokes its tokens.
- The server serves its own `qt` binary at `GET /v1/cli`, so CI installs a
  client matching the server's version. Only the server's platform is
  available, usually linux/amd64.

**GitLab:** this repo's CI/CD component, `templates/qt.yml`, installs qt and
runs a command (by default `qt done --merged="$CI_COMMIT_BEFORE_SHA..$CI_COMMIT_SHA"`)
in `.post`, with `needs: []`, on pushes to the default branch and on
pipelines run from the UI there:

```yaml
include:
  - component: $CI_SERVER_FQDN/<group>/cutie/qt@<ref>
    inputs:
      url: https://cutie.example.com       # also the job token's audience
      # command: qt advance --merged="$CI_COMMIT_BEFORE_SHA..$CI_COMMIT_SHA" --to merging
```

**GitHub Actions:** the `actions/setup-qt` action installs qt and sets
`CUTIE_URL`, and later steps run `qt`:

```yaml
on:
  push:
    branches: [main]
permissions:
  id-token: write
  contents: read
jobs:
  ticket-done:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with: { fetch-depth: 0 }
      - uses: <owner>/cutie/actions/setup-qt@<ref>
        with:
          url: https://cutie.example.com
      - run: qt done --merged="$BEFORE..$GITHUB_SHA"
        env:
          BEFORE: ${{ github.event.before }}
```

Without a policy, the same jobs work with a masked `CUTIE_TOKEN` CI variable: a
service token an admin mints (Settings → Agent tokens with "Acts as", signed
in through the identity provider, or `qt admin token add` on the server).

## Load & correctness

```sh
bin/qtload -url http://localhost:8080 -token $ADMIN_TOKEN -data ./data -agents 32 -tickets 5000 -chain 5
                           # mints its agents with qt admin token add in the server's data dir
bin/qt admin verify acme   # event replay == stored projections

# Chaos: SIGKILL/SIGTERM/SIGSTOP the server and drop/truncate/slow connections
# while agents, an SSE watcher and a change-feed follower run; then check no
# acked write was lost or duplicated, the feed is gap-free, the follower
# matches the server and verify passes.
bin/qtchaos -duration 60s                  # also: -sync normal, -lock, -seed N
                                           # the temp work dir is removed on PASS and
                                           # kept (path printed) on FAIL or with -keep
bin/qtchaos -scenario restore              # server restored from an older backup

# Search relevance: replay blind agent queries over a fixed 20k-ticket corpus
# and compare with the recorded baseline (on demand; docs/design.md §12).
make eval-search                           # EVALFLAGS=-update records a new baseline
```

## Deploy

### Docker

`make docker` builds `cutie:<git version>`: a distroless, non-root
image with the web UI embedded. The build stamps the short git commit
(`VERSION`, from `git describe --always --dirty`; pass `--build-arg
VERSION=...` when building without make, since `.git` is not in the build
context) into both `qt` and the UI. On the default branch CI tags each merge
`YYYY.MM.DD.N` (UTC date, N the nth release that day) and builds the image
as `<tag>+<short sha>`, also pushed as `:<tag>`; no manual tagging. `make build` and `make web` stamp it
too. The web UI shows the server's version at the bottom of the left rail
and under Settings → About, and flags a tab whose UI build differs from the
server's. Builds without git info report `dev`. All state is under `/data`:
SQLite (`system.db` plus one database per workspace under `tenants/`) and
attachment bytes under `blobs/` (`<workspace id>/<object[:2]>/<rest>`, one
randomly named object per attachment, nothing to configure); mount a host directory there. It must be a local
filesystem (SQLite WAL does not work over NFS/SMB). `qt serve` migrates both kinds of database on
open; an older `qt` refuses a database a newer one migrated, so roll back
by restoring a backup rather than by running the old binary.

Attachment bytes can live in S3 or an S3-compatible store (MinIO, Garage,
SeaweedFS, R2, ...) instead. `qt serve` uses S3 only when
`AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` are both set (only one set
is a startup error), and then needs:

- a bucket: `--blob-bucket` / `CUTIE_BLOB_BUCKET`, which must already exist
  (checked at startup);
- a region: `AWS_REGION`. S3-compatible servers usually accept any, such as
  `us-east-1`, but one must be set;
- for a non-AWS target, `AWS_ENDPOINT_URL` (for example `http://minio:9000`),
  and usually `--s3-path-style` / `CUTIE_S3_PATH_STYLE=1`.

Other `AWS_*` settings follow the AWS SDK's usual rules. Keys mirror the
directory layout (`<workspace id>/<object[:2]>/<rest>`). An upload is
spooled under `<data>/blobs-spool/` while it is hashed, then sent to the
bucket. The server logs which store it chose at startup. The container runs as uid/gid 1000, the first user on most
Linux hosts, so a directory you created works as-is (on macOS, Docker
Desktop ignores bind-mount ownership). If the directory belongs to someone
else, set `CUTIE_UID`/`CUTIE_GID` (Compose) or `--user`, or `chown 1000:1000` it.

With Compose, point `CUTIE_DATA_DIR` at the host directory (env or `.env`):

```sh
mkdir -p data && cp .env.example .env    # CUTIE_DATA_DIR=data/
docker compose up -d --build
docker compose run --rm qt admin workspace add acme
docker compose run --rm qt admin token add acme root --scope admin
CUTIE_URL=http://localhost:8080 CUTIE_TOKEN=cutie_... qt project add AUTH "Auth service"   # or in Settings
```

Compose publishes the API, MCP and UI on `127.0.0.1:8080` (`CUTIE_BIND`,
`CUTIE_PORT`); put a TLS proxy in front for anything beyond localhost. Metrics
and `/healthz` stay on the unpublished internal port 9090, and the image's
`HEALTHCHECK` probes it with `qt admin healthcheck`. Snapshots land in
`$CUTIE_DATA_DIR/backups`; ship them off the host. `run --rm` starts a one-off
container on the image's `qt` entrypoint against the same data directory
(about 0.3 s). It is a separate process from the server, so a
`qt admin token rm` (or `rotate`) takes effect within the server's 30 s auth
cache TTL rather than immediately.

Without Compose:

```sh
docker run -d --name cutie -p 127.0.0.1:8080:8080 \
  -v "$PWD/data:/data" cutie:latest
```

### Kubernetes

One replica on a node-local volume. For deploys with no failed requests, let
the new pod start beside the old one: `qt serve` waits for the data
directory's writer lock (`server.lock`), holding the requests it gets until
the old server has drained and exited, so the two never write at once (see
`docs/design.md` §12, "Deploy hand-off").

```yaml
spec:
  replicas: 1
  strategy:
    type: RollingUpdate
    rollingUpdate: {maxSurge: 1, maxUnavailable: 0}
  template:
    spec:
      terminationGracePeriodSeconds: 20
      containers:
        - name: qt
          readinessProbe:            # 200 while serving or waiting to take over
            httpGet: {path: /readyz, port: 9090}
            periodSeconds: 1
            failureThreshold: 1
          livenessProbe:
            httpGet: {path: /healthz, port: 9090}
            periodSeconds: 15
            failureThreshold: 4
          lifecycle:
            preStop:
              sleep: {seconds: 3}    # keep serving while the ingress drops this pod
```

Both pods mount the same volume, so it must stay on one node (hostpath or
local volumes are). If the volume can only attach to one pod or moves
between nodes, use `strategy: Recreate` instead, which leaves a gap of a few
seconds. Use `Recreate` too to roll back to an image older than the writer
lock, which would not wait for it.

### AWS

`Dockerfile` builds a distroless image. `deploy/tofu` is an OpenTofu module
for a single EC2 node in `ca-central-1` (Canadian data residency enforced by
variable validation) with an EBS data volume, Caddy TLS, and snapshot
shipping to an in-region S3 bucket.

## License

[MIT](LICENSE)
