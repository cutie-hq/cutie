# cutie — design draft

Status: **implemented (v1)** · 2026-11-05 — see §12 for decisions made during the build-out

A hosted, headless ticketing service built for teams of agents (and the humans
directing them). Its two features are **simplicity** and **speed**.

Items marked **(proposed)** are reasonable defaults that have not been decided
yet; everything else reflects decisions already made. Open questions are
collected in §11.

---

## 1. Why this exists

Jira and GitHub Issues are slow, and their slowness costs agents more than it
costs humans — but not where people usually look.

An agent's wall-clock time is dominated by LLM inference (seconds per turn).
Shaving a ticket call from 300 ms to 3 ms is invisible next to that. What an
agent *does* feel:

1. **Round trips per task.** "Find unclaimed work → read → claim → re-read to
   confirm" is four tool calls and four inference turns on Jira/GitHub. It
   should be one call.
2. **Payload size.** A Jira issue response is 5–20 KB of JSON. Every byte is
   input tokens — slower and more expensive.
3. **Polling.** Agents waiting on state burn calls and turns.

So the design optimises in this order:

1. **Fewer turns** — operations shaped around what agents actually do.
2. **Fewer tokens** — terse responses by default.
3. **Lower latency** — microsecond server time, millisecond network time.

The differentiator is *agent-native semantics* (atomic claim, leases,
dependency-driven readiness, watch-with-cursor, batch transactions, token-cheap
responses). Raw speed alone is table stakes — Linear is already fast for humans.

### Design principles

Use these to judge any new feature or change. Each one records a choice we
made deliberately, the alternative we rejected, and the reason.

| Principle | Rejected alternative | Why |
|---|---|---|
| One call per agent intent (`claim_next`, `complete` → `unblocked`, CAS errors carry current state) | Generic CRUD that agents chain together | Every extra call is an inference turn, which costs seconds. |
| Terse by default; more only through `fields=` | Full objects echoed back | Every byte is input tokens. |
| Dependencies drive scheduling (§5) | Advisory "blocked by" links | Agents don't maintain links that change nothing. When `claim_next` refuses blocked work, keeping dependencies accurate is how an agent gets work. |
| `parent` (tree) and `depends_on` (DAG) are separate fields (§2.2) | One "depends on / parent" field | One field can't say "five subtasks in this epic, three of which can run in parallel". |
| `assignee` (ownership) and `lease` (current claim) are separate (§5.4) | Assignee doubling as the "working on it" marker | A crashed agent would leave a stale owner; a lease just expires. |
| Fixed categories with team-named statuses and open transitions (§3) | A workflow engine with a transition graph | That is where Jira's complexity and slowness come from. Agents legitimately send work backwards. |
| "Blocked" is derived (§3.3) | A blocked status | A hand-set status goes stale. |
| Every status is a claim queue (§5.5) | Separate queues or roles subsystems | Hand-offs like impl → review → QA fall out of one primitive. |
| `satisfies_deps` is set per status (§5.3) | Per-edge dependency rules | Readiness stays a single counter per ticket. |
| Labels are free-form `key:value`, interned and held as bitmaps (§4) | Custom fields | They cover about 90% of what custom fields are used for, and filters cost microseconds. |
| Workspace-level read/write/admin (§9) | Per-ticket or per-field ACLs | Permission checks stay O(1). |
| In-memory state, one writer per workspace, event log as truth (§7) | A shared database on the hot path | One team's data is tiny. Audit history, watch and replay come for free. |
| Co-locate with agents (§7.4) | Optimising for human latency | Once the server takes about 1 ms, network distance is the budget. |
| Measure p99 (§8) | Averages | Jira's problem is the 2-second tail. |
| The API is the product; a UI only views it | A UI-first product | Agents are the primary users. A UI that grows its own semantics splits the model. |

### Non-goals

- Custom-field engines, workflow designers, plugin systems.
- Fine-grained (per-ticket/per-field) permissions.
- Being a human-first UI product. A UI may come later; the API is the product.
- Cross-workspace dependencies.
- **Server-side automation rules ("facts out, no rules in").** The server
  emits facts (events) and accepts API calls. It never stores "when X
  happens, do Y" rules. Outbound webhooks (T-101) pass this test because
  they only publish the event stream over another transport; the automation
  lives in the receiver. Inbound triggers (e.g. "a merge completes the
  ticket") are the team's CI or scripts calling the API. This is the test
  for every future integration (§12, "Outbound webhooks").

---

## 2. Data model

### 2.1 Ticket

Deliberately small. Extensibility comes from labels and `meta`, not schema.

| Field        | Type                          | Notes |
|--------------|-------------------------------|-------|
| `id`         | string                        | The project's prefix and the ticket's number in it, e.g. `AUTH-12` (§12, Projects) |
| `title`      | string                        | |
| `body`       | string (markdown)             | The full task. For agent work, this is the spec. |
| `status`     | status ref                    | See §3. Carries a category + team-defined name. |
| `assignee`   | principal ref, optional       | **Ownership** — who is accountable. Not "who is working on it now" (that's the lease, §5). |
| `priority`   | small int                     | Scale TBD (§11). |
| `labels`     | string[]                      | See §4. |
| `parent`     | ticket ref, optional          | **Hierarchy** — at most one. Forms a tree. |
| `depends_on` | ticket ref[]                  | **Ordering** — forms a DAG. See §5. |
| `links`      | `{type, id\|url}[]`           | Non-scheduling references to a ticket (`relates`, `duplicates`) or an http(s) URL (`mr`: the ticket's merge request). No semantics. |
| `meta`       | JSON object                   | Opaque escape hatch. Not indexed. |
| `version`    | u64                           | Monotonic; used for compare-and-set (§6.2). |

**Derived (computed, never written by clients):**

| Field             | Meaning |
|-------------------|---------|
| `ready`           | Claimable for its first stage: in a `todo` status, no live lease, all deps satisfied. |
| `blocked_by_open` | The subset of `depends_on` not yet satisfied. |
| `unblocks`        | Tickets that list this one in `depends_on`. |
| `lease`           | Current active claim, if any (§5.4). |
| `reporter`        | Who created it: the `ticket.created` event's actor; immutable (§12, People on tickets). |

### 2.2 Parent vs depends-on are separate on purpose

They are different relations, and conflating them is a root cause of
dependency tracking going unused:

- **`parent` = decomposition.** "T-12 is part of epic T-10." Tree.
- **`depends_on` = sequencing.** "T-14 can't start until T-12 and T-13 are
  done." DAG.

Siblings under one parent frequently depend on each other; dependencies
frequently cross epics. Keeping them separate lets you say "these five subtasks
belong to this epic, and three of them can run in parallel."

---

## 3. Status

### 3.1 Fixed categories, team-named statuses

There are exactly **four hard-coded categories**:

| Category    | Meaning |
|-------------|---------|
| `todo`      | Not started. |
| `active`    | In flight (any stage). |
| `done`      | Completed successfully. |
| `cancelled` | Closed without completion. |

All system semantics — readiness, claiming, unblocking — key off the
**category**, never the name.

Each workspace defines its own **statuses**, each mapped to a category. Many
statuses may map to one category; this is the intended use:

```
backlog      (todo,   0)
todo         (todo,   1)
in_progress  (active, 0)
in_review    (active, 1)
in_qa        (active, 2)
done         (done,   0)
wontfix      (cancelled, 0)
```

### 3.2 Status definition

```
name            string
category        todo | active | done | cancelled
position        int        # ordinal within the category
satisfies_deps  bool       # default false; see §5.3
allowed_next    string[]?  # optional guardrail; NOT in v1
```

- **`position`** gives a total order for boards and for `advance(T)`, which
  moves a ticket to the next status in order. It is ordering, not workflow.
- **Transitions are open.** Any status → any status. Agents legitimately move
  work backwards (QA fails → `in_progress`). Enforced transition graphs are
  where Jira's complexity lives. `allowed_next` is reserved for later if a
  team needs a guardrail.
- Stored as a small int; display names are a per-workspace lookup.

### 3.3 "Blocked" is never a status

Blocked is derived from the dependency graph (`blocked_by_open` non-empty). A
manually-set "blocked" status goes stale; a derived one can't.

---

## 4. Labels

### 4.1 API: free-form strings

- Normalised on write: lowercase, trimmed.
- Auto-created on first use.
- **Convention: `key:value`** — `area:auth`, `type:bug`, `model:opus`. This
  covers ~90% of what custom fields are used for. Filters support key
  wildcards: `area:*`. The label list filters by pattern too (§12).

### 4.2 Storage: interned

- Per-workspace label dictionary: `string → u32`.
- Tickets hold a small list of label ids.
- In memory, one **roaring bitmap per label** (and per status, per category,
  plus a `ready` bitmap). Filters like `area:auth AND type:bug AND ready` are
  bitmap ANDs — microseconds.

### 4.3 Label drift

Agents will invent `bug`, `bugs`, and `defect` in the same afternoon.

- **Strict mode** (per-workspace, opt-in): unknown labels are rejected with a
  nearest-match suggestion (`unknown label "bugs" — did you mean "bug"?`).
- The MCP tool description includes the workspace's known labels so agents
  pick existing ones first.

---

## 5. Dependencies and work allocation

The goal is that dependencies **drive behaviour**, not just document intent.
Jira, GitHub and GitLab can record blocked-by links, but finding the most
urgent unblocked ticket takes many calls to fetch tickets and follow links, and
calls are what we minimise. Here, `claim_next` refuses blocked work, so keeping
deps accurate is how an agent gets work at all.

### 5.1 Graph rules

- `depends_on` must form a DAG. **Cycles are rejected at write time**, and the
  error names the cycle (`T-12 → T-14 → T-12`).
- Dependencies are within a workspace only.

### 5.2 Readiness bookkeeping

Each ticket keeps an in-memory counter of **unsatisfied dependencies**.

- When a ticket enters a dep-satisfying status, decrement the counter on each
  ticket in its `unblocks` set. Any that hit zero become claimable.
- When a ticket leaves a dep-satisfying status (e.g. reopened), increment them
  back.
- Cost is O(out-degree) per transition regardless of graph size.

### 5.3 What satisfies a dependency

- By default, a dependency is satisfied when it reaches a **`done`-category**
  status. (`cancelled` does **not** satisfy — see §11.)
- A status may set `satisfies_deps: true` to unblock dependents early — e.g.
  `in_review` for stacked-PR workflows where T-14 can start once T-12's PR is
  up. It is per-status, not per-edge, to keep bookkeeping a single counter.

### 5.4 Leases (separate from assignee)

| Concept    | Meaning | Lifecycle |
|------------|---------|-----------|
| `assignee` | Ownership | Set deliberately; changes rarely. |
| `lease`    | "Agent X is working on this stage right now" | Set by `claim_next`; expires automatically. |

```
lease = { holder, status, acquired_at, renewed_at, expires_at }
```

- `claim_next` grants a lease with a TTL; `heartbeat` renews it by that same
  length (it takes no TTL of its own).
- **A status change releases the lease.** The ticket re-enters the claimable
  pool for its new status. The exception is `advance(hold: true)` (§12): the
  holder moves the ticket and keeps the lease, in one transaction.
- A crashed agent's lease expires; the ticket becomes claimable again without
  touching the assignee.
- Lease history (holder per stage) is retained in the event log.

**Process-held leases: `qt watch --hold`.** An agent inside a long tool call
can't heartbeat, so the CLI can hold its leases for it: `qt watch --ids T-1,T-2
--hold` renews every lease the caller already holds on those tickets for as
long as the watch runs, and stops when it exits (timeout, `--once`, a signal,
a crash), after which the lease expires as usual. The lease stays tied to a
live process.

- **Renew only, never claim.** Before each heartbeat it reads the lease and
  checks the holder is the caller (`/v1/me`), since an admin's heartbeat
  renews anyone's lease. A ticket not held is reported, never taken.
- **Cadence:** at once, then each lease at half its own length, measured as
  the heartbeat response's `expires_at` minus now (the ticket read has no
  `renewed_at`). A client clock off by half the ttl or more could renew late.
  A network error or 5xx is retried after 5 s, and so is a renewal
  unanswered after 10 s (a connection the network silently dropped would
  otherwise stall every renewal until the OS gives up on it).
- **Failure:** a refused check or renewal (no lease, someone else's, ticket
  gone) prints one line, `T-1 lease lost: <why>`, and the resume cursor
  `(next: --since N)`, and exits **3**, with or without `--once`; any other
  failure exits 1. Only a failed renewal ends it, not lease events in the
  stream: a held lease ends by expiry (prevented), a status change or release
  (the holder's own), or an admin, so finding out within half a ttl is enough.
- CLI only: MCP calls are short-lived and can't hold.

### 5.5 Every status is a claim queue

A ticket is **claimable** under a filter when:

1. its status matches the filter (default: the first `todo` status), **and**
2. it has no live lease, **and**
3. all of its dependencies are satisfied.

`ready` (§2.1) is just this predicate for the first `todo` status.

This turns status names into stage queues. Different agents pull different
stages:

```
claim_next(status="todo",      labels=["area:auth"])   # implementer
claim_next(status="in_review", labels=["area:auth"])   # reviewer
claim_next(status="in_qa")                             # QA agent
```

That generalises a pipeline like impl → qa → review into one primitive.

To take specific tickets, `claim(ids)` leases every named ticket in one
transaction, in whatever status it sits, or none of them
(`claim(ids=["T-4","T-7"])`, `qt claim T-4 T-7`). It refuses a ticket that is
leased, blocked, a container or finished, and then says why for each.

---

## 6. API

Transports: HTTP/JSON, MCP (streamable HTTP), and a CLI. Same operations in
each.

### 6.1 Operations

| Operation | Purpose |
|-----------|---------|
| `claim_next(filter, lease_ttl)` | Atomically pick the highest-priority claimable ticket matching the filter and lease it. One call replaces find → read → claim → confirm. |
| `claim(ids, lease_ttl)` | Lease every named ticket, all or none; if any can't be claimed, say why for each. |
| `heartbeat(id)` | Extend a lease. |
| `release(id)` | Give up a lease without changing status. |
| `advance(id, to?, hold?)` | Move to the next status by `position`, or to the status named in `to`; releases the lease, or with `hold` keeps the caller's lease in the new status. |
| `complete(id)` | Move to `done`. **Returns `unblocked: [...]`** — the tickets that just became claimable — so an orchestrator can fan out immediately. |
| `get(id, fields?)` | Read one ticket. Terse by default. |
| `query(filter, fields?, cursor?)` | Filter by status/category/labels/assignee/parent/ready. |
| `update(id, patch, if_version)` | Compare-and-set write. |
| `batch(ops[], atomic=true)` | Many ops, one transaction. Supports temp ids. |
| `watch(filter, since=cursor)` | Stream of changes. SSE/WebSocket, plus a long-poll form for MCP tools. |
| `get_plan(root)` | The dependency DAG under a ticket, grouped into **parallel waves**, with the **critical path** marked. |
| `delete(id, if_version)` / `delete_comment(id, comment)` | Permanent (§12). Tickets: admin only; prefer cancelling. Comments: the author or an admin. |

### 6.2 Write semantics

- **Compare-and-set everywhere.** Writes carry `if_version: N`. No locks, no
  read-before-write. A version mismatch returns the current version and a
  compact diff so the agent can retry without a separate read.
- **Idempotency keys** on every write. Agents retry a lot.
- **Responses are patches.** Writes return the changed fields + new version,
  not the whole object, and never echo text the client sent (§12).

### 6.3 Batch / plan creation

A planning agent should be able to create an epic, its children, and their
dependency edges in a single atomic call, so a plan never appears half-wired:

```jsonc
{
  "atomic": true,
  "ops": [
    { "op": "create", "ref": "$epic", "title": "Auth rewrite" },
    { "op": "create", "ref": "$a", "parent": "$epic", "title": "Token store" },
    { "op": "create", "ref": "$b", "parent": "$epic", "title": "Session API",
      "depends_on": ["$a"] },
    { "op": "create", "ref": "$c", "parent": "$epic", "title": "Login UI",
      "depends_on": ["$b"] }
  ]
}
```

Temp refs (`$name`) resolve to real ids within the batch; the response maps
them. Cycle checks run over the whole batch before commit.

### 6.4 Token-cheap responses

- Default field set is a summary: `id, title, status, assignee, priority,
  labels, ready, version`. `body` and graph fields only on request
  (`fields=`).
- Short ids, no nulls/empties in output, no echoed request data.
- Target: **< 300 tokens** for a default ticket read.

### 6.5 Watch

- Every mutation has a monotonically increasing **cursor** (log offset).
- `watch(filter, since=cursor)` replays from the cursor, then streams.
  Reconnect-safe by construction (like k8s `resourceVersion`).
- Responses carry `cursor_ts` (the timestamp of the event at the cursor).
  Clients send it back as `since_ts`; a cursor ahead of the log, or one
  naming a different event, gets `410 cursor_reset` (the server was
  restored from a backup or lost commits under `--sync normal`). The client
  must drop local state and resync from 0.
- Unloading an idle workspace wakes its long-pollers, so they re-poll the
  reopened workspace instead of sleeping on the old one.
- An acked write is already on the feed: a client that reads the cursor or
  follows the feed after its write succeeds sees that write (§12, T-189).
- Long-poll form for MCP: "block until something matching changes, or 30 s".
- Filters, on all three feeds (`/v1/watch`, `/v1/changes`,
  `wait_for_changes`): `types` (or prefixes), `ids`, `project`, and
  `exclude_actors` (principals whose events to drop; `me` is the caller).
- The SSE stream (`/v1/watch`) re-checks its credential (cached; revoking
  clears the cache) before every batch and after every keepalive, like
  `/v1/ws`. A revoked token, signed-out session or removed person gets no
  further event, and the stream ends at the next event or keepalive (at
  most 15 s idle); the reconnect gets the 401 (T-207).

### 6.6 Web UI transport

The browser holds the whole board in memory and follows the log, so every
view (board, list, filters) is local and changes render within a frame.
The one exception is the search box, since bodies are not in the snapshot.

- `GET /v1/snapshot` returns every ticket (without bodies), projects,
  statuses, labels and settings under one read lock, at cursor `seq`;
  gzipped it is ~0.5 MB for 20k tickets. Bodies are fetched when a ticket
  is opened. Rows carry their `id` and refer to each other by the internal
  `n`; the browser interns ids to numbers of its own, as it does labels.
- `GET /v1/ws?since=<seq>&since_ts=<ts>` streams JSON frames: `hello`
  (with the starting cursor), then `events` batches of the same events SSE
  sends. The browser folds each diff into its copy.
- A snapshot can be one group commit ahead of the log (reads see applied,
  not yet committed, state). The socket therefore waits up to 3 s for the
  log to reach `since` before checking the cursor, rather than resetting.
- On `cursor_reset` the server sends a `reset` frame and closes with 4410;
  the browser reloads the snapshot. Unloading the workspace closes with
  1012 and the browser reconnects from its cursor. The token is re-checked
  before every batch and after every keepalive ping, so a revoked token
  gets no further event, and the socket ends with an `error` frame and
  close 4401 at the next event or ping (at most 20 s idle).
- Writes use the ordinary REST endpoints with `if_version` and are shown
  optimistically, rolled back if rejected. A browser's writes to one ticket
  chain (T-194): each waits for the one before and sends the version it
  produced, so a quick second edit never conflicts with the first. The board
  shows the server's latest copy with the edits still saving on top. Another
  client's write in between still conflicts, and so does every edit queued
  behind it: one toast each.
- The search box matches ids and titles locally as you type, and unions in
  `GET /v1/tickets?q=` (full text over title, body and comments, every word as a
  prefix, `match=all&order=n`, `fields=id`, all pages) 150 ms after typing
  stops. `match=all` keeps the box to tickets with every word (no any-word
  fallback, which would fill the board with loose matches), and `order=n`
  skips the relevance ranking the board doesn't use (T-71). The index is
  porter-stemmed, so whole words match their other forms (`connections`
  finds "connection" and "connected") and a prefix matches stems. A
  half-typed word that runs past its stem (`searchi`, stem `search`) is
  expanded (T-44, §12 row 9): it also matches what a whole-word search for
  each word in the workspace starting with it would. So `searchi*` finds
  "searching", and with it "search" and "searched" — the stem family the
  finished word finds, so the hits don't jump when the word is completed.
  Whether a ticket that only says "search" matches `searchi*` therefore
  depends on some ticket containing a word that starts with "searchi". A
  prefix is matched on stems only, as before, when it is under 3 letters
  (still inside any stem: porter keeps at least two), when more than 64
  words start with it (short, common prefixes, which rarely run past a
  stem), or when it is non-ASCII or more than one token (`foo-ba*`). Whole
  words are never expanded, so agents' plain-word searches are unchanged.
  Typing aborts the request in flight; a change to a
  ticket's text or comments (live, or the user's own edit) re-runs the search, at
  most once a second per page of hits; a failing search is reported once
  per query. A search the server refuses as `too_broad` (over 10,000
  matches) shows "Too many matches — keep typing" at the end of the
  filter row instead, with no toast, and the board keeps the local
  id/title matches; the note stays up while typing until the next answer.
  The query is one FTS5 `MATCH` over one row per ticket (§12 row 9), with
  no per-word ticket sets to intersect: on 20k tickets with 60k comments the
  two-word prefix search the box sends takes 1.1 ms p50 / 1.7 ms p99 in
  the server (it was ~10 / 12 ms with comments in a separate index; see
  "Benchmarks").
  Id-shaped queries (including a bare `T-`) and one-character queries stay
  local. The ticket picker and the command palette stay title/id only.
  While any filter is active (the box, labels, assignee, priority, epic,
  hide-epics), a collapsed lane's rail shows its matching count — 0 included — instead
  of the lane total, so a hit hiding in a collapsed lane is visible; the
  expanded header's "N of M" is unchanged (T-45).

The built UI is embedded in `qt` (`internal/ui`, `go:embed`); every non-API
`GET` serves it, with hashed assets cached as immutable.

---

## 7. Architecture

### 7.1 Key insight: a team's data is tiny

100 k tickets with bodies is a few hundred MB at most. It fits in RAM. That
licenses a much simpler and faster design than a typical web app.

### 7.2 Shape

```
           ┌────────────── router (tenant → node) ──────────────┐
clients ──►│                                                    │
           └───────┬───────────────────┬───────────────────┬────┘
                   ▼                   ▼                   ▼
              node A               node B               node C
          ┌─────────────┐
          │ tenant t1   │  single writer per tenant
          │  in-memory  │  ── materialised state + bitmaps + DAG counters
          │  event log  │  ── append-only, source of truth
          │  SQLite WAL │  ── durable, group-committed
          └──────┬──────┘
                 ▼
          object storage (continuous replication)
```

- **Single writer per tenant.** Each workspace is owned by exactly one
  process. All mutations are serialised in-process — no distributed locking,
  no consensus on the hot path.
- **Reads from memory.** No query planner, no ORM, no network hop to a DB.
- **Event-sourced.** Every mutation is an append to a per-tenant log; current
  state is a projection. Audit history, `watch`, lease history, and replay fall
  out for free.
- **Durability:** per-tenant SQLite in WAL mode (or a custom append-only log),
  **group commit** — batch fsyncs on NVMe. Continuous replication to object
  storage (Litestream-style) for disaster recovery.
- **Search:** SQLite FTS5 per tenant, or in-memory Tantivy if ranking matters.
- **Sharding:** tenants are spread across nodes by the router. Tenants move by
  snapshot + log tail.

### 7.3 Implementation

- A single static binary (see §12, "Implementation shape"). Keep GC and
  allocation pressure off the hot path: compact, interned state, and
  workspaces unloaded when idle.
- Persistent HTTP/2 connections; avoid per-call TLS handshakes.
- MCP over streamable HTTP.

### 7.4 Placement

Once server time is ~1 ms, network distance *is* the latency budget.

- **Co-locate with agents, not humans.** Agents run in cloud regions. Primary
  region: **Canada (e.g. `ca-central-1`)** — same-region RTT ≈ 1 ms, and
  satisfies Canadian data-residency requirements.
- No multi-region writes. If multi-region reads are ever needed, use read
  replicas fed by the event log; writes go to the tenant's home.

### 7.5 Client-side replica (dropped)

Built as `qt sync`, then removed (T-138): see §12 "`qt sync` removed".

---

## 8. Performance targets

Measure **p99**, not p50 — Jira's problem is the 2-second tail, not the median.

| Metric | Target |
|--------|--------|
| Server time per request | p99 < 5 ms |
| Same-region round trip | p99 < 8 ms |
| Tool calls to pick up and start a ticket | 1 |
| Tokens per default ticket read | < 300 |
| Durable writes per node (group commit, NVMe) | tens of thousands/s **(to validate)** |

Measured numbers are in §12: `qtload` under concurrent load in
"Measured", and the per-operation `make bench` baseline for spotting
hot-path regressions in "Benchmarks".

---

## 9. Auth and tenancy

- A **workspace** is the tenant and the unit of isolation, sharding, and
  permissions.
- Permissions are **coarse, workspace-level** (e.g. read / write / admin) so
  evaluation is O(1). No per-ticket ACLs.
- Principals are humans and agents; both can be assignees and lease holders.
- Token format, identity provider, and agent-identity model: TBD (§11).
- **Local boards** (`qt init`) take no token: the daemon's Unix socket
  (0600) is the boundary, every caller is an admin, and the `X-Cutie-As`
  header names the actor. Only the socket's handler reads it (§12).
- **Browser sessions.** A browser signs in through an OIDC provider or
  with a token (`POST /v1/session {token}`); either way the server creates
  a session in the control DB and the `cutie_session` cookie (HttpOnly,
  SameSite=Strict, Secure over TLS) holds its id, never a token (§12, "Web
  sign-in"). Revoking the session, the token it came from, or the person
  ends it. The cookie is accepted on `/v1` routes and `/v1/ws`, never on
  `/mcp`. Cookie-authenticated writes, sign-in and sign-out must be
  same-origin (`Sec-Fetch-Site: same-origin`, or `Origin` matching
  `Host`); a cookie-authenticated WebSocket must have an `Origin` matching
  `Host`, since browsers send no fetch metadata on the handshake. Bearer
  requests are unaffected.
- **CLI sign-in.** On a server with OIDC, `qt auth login` runs a device
  sign-in (RFC 8628 shape): the CLI shows a code, a signed-in browser
  approves it at `/device`, and the CLI gets an ordinary `cutie_` token owned
  by that person (§12, "CLI device login").
- **Tokens never create tokens.** Only a browser signed in through OIDC, or
  the server's `qt admin token add|rotate`, mints or rotates a token or
  approves a device or MCP sign-in; a bearer token or a token sign-in is
  refused unless the server opts in with `--insecure-token-minting` (§12,
  "Only sessions mint tokens").

---

## 10. Spike plan

Validate the risky parts before committing:

1. Single-tenant server: in-memory model + SQLite WAL event log.
2. Operations: `claim_next`, CAS `update`, `complete` (with `unblocked`),
   `batch` with temp refs + cycle check, `watch`.
3. Ready-count bookkeeping under contention.
4. Load generator: N concurrent agents claiming from shared and
   dependency-chained queues. Report p50/p99/p999 and throughput; verify no
   double-claims and no lost unblocks.

---

## 11. Open questions

1. **Priority scale** — `0–3` / `0–4` fixed, or numeric with free ordering?
2. **Ticket id format** — per-workspace `T-1234`, or per-project prefixes
   (`AUTH-12`)?
3. **Does `cancelled` satisfy a dependency?** Proposed: no — dependents stay
   blocked and surface for a human/agent to re-plan. Alternative: a
   per-workspace switch.
4. **`claim_next` ordering** — priority then age? Should critical-path tickets
   be boosted?
5. **Comments / activity** — are comments tickets-adjacent records, or just
   events in the log? (Not in the field list yet.)
6. **Body edits** — full replace vs. text patches for long bodies.
7. **Lease defaults** — TTL, max TTL, behaviour of `complete` from a
   non-holder.
8. **Auth** — token type, IdP, how agents are identified vs. the humans who
   run them.
9. **Search** — FTS5 vs. Tantivy; is semantic search in scope?
10. **UI** — read-only board first? Out of scope for v1?

---

## 12. Decisions made during the build-out

These resolve §11 and record where the implementation differs from the
draft above. Where they conflict, this section wins.

### Resolved open questions

| # | Question | Decision |
|---|----------|----------|
| 1 | Priority scale | `0–3`, **0 = most urgent**, default `2`. |
| 2 | Ticket ids | Per-project `<PREFIX>-<n>` (T-50, see Projects below): a project owns the prefix and numbers its tickets. The internal `n` is a workspace-wide dense index that is never shown. Before T-50 it was per-workspace `T-<n>`. |
| 3 | Does `cancelled` satisfy a dependency? | **Yes** — cancelled unblocks dependents, same as done. |
| 4 | `claim_next` ordering | Priority ascending, then creation order (oldest first). No critical-path boost yet. |
| 5 | Comments | First-class records (`comments` table), also emitted as `comment.added` events. Read with `fields=+comments`, or as part of `fields=all` on a single ticket (T-246, below). Immutable; the author (write scope) or an admin can delete one (`comment.deleted`, see below). A comment can carry an `outcome`, `passed` or `failed`: its stage's result (§12, "Outcome comments"). |
| 6 | Body edits | Full replace. |
| 7 | Leases | Claim TTL default 5 min, min 5 s, max 1 h; a heartbeat takes no TTL and renews by the lease's own length. Only the holder (or an admin) may heartbeat/release. Any writer may complete/advance; a status change releases the lease, except the holder's own `advance(hold: true)`. |
| 8 | Auth | Per-principal workspace API tokens (`cutie_...`), sha256-hashed at rest, scopes read/write/admin. 30 s auth cache, so revocation takes up to 30 s. IdP later. **Since T-114:** humans sign in to the web UI through an OIDC provider (explicit invites), browsers hold server-side sessions, and tokens are owned by the person who minted them (§12, "Web sign-in"). |
| 9 | Search | SQLite FTS5 (porter stemming), terms quoted so user input can't inject FTS syntax; `word*` for prefix. Indexes title, body and comments as **one row per ticket** in `tickets_fts` (rowid = ticket `n`; columns title, body and comments, the comments joined in id order; migration 0006, which replaced 0005's separate `comments_fts` and backfills on the first start). The table is contentless with `contentless_delete=1`: it holds postings only, no copy of the text, and a row is deleted by rowid without its old values. Triggers rebuild a ticket's row (delete, then re-insert from the `ticket_text` view) on ticket insert, title/body update and delete, and on comment insert and delete, so a deleted comment or ticket leaves the index. Words AND across the whole ticket inside one FTS5 `MATCH`: each must appear in its title, body or any comment, and a hit returns the ticket. **Prefixes past the stem** (T-44, migration 0007): FTS5 stems a prefix query's text and a prefix only matches a stem, so `searchi*` (stem `search`) found nothing. A second, small index, `search_words`, holds the workspace's unstemmed vocabulary: contentless (`contentless_delete=1`), `detail='none'`, `unicode61`, one row per text unit (rowid `-n` is a ticket's title and body, rowid = comment id is one comment), so a comment add tokenizes only that comment, never the thread. For each prefix term of 3+ ASCII letters/digits, `Search` lists up to 64 words starting with it (`fts5vocab` range scan), stems them with SQLite's own porter (a pool of at most 4 private in-memory databases, `store.stemPool`, so it always agrees with the index and needs no Go stemmer), and ORs into the term the words whose stem the stem prefix misses: `("searchi"* OR "searching")`, still one `MATCH`, terms joined with an explicit `AND`. The hit set is the stem family of those words (§6.6). Chosen in the T-44 spike over a second full unstemmed index (literal prefixes broke finished words in the search box, `connections*` → "connection"; it doubled the FTS bytes and added ~2 ms p99 to a comment on a long thread) and over sending finished words whole from the UI (a web change, and two half-typed words found nothing): +7% database bytes at 20k tickets / 60k comments; comment add on a 50 × 2 KB thread unchanged within noise (a plain ticket's +0.06 ms p50); a search with a prefix term +0.1–0.5 ms p99 for the vocabulary lookup and stemming, whole-word searches unchanged (see "Benchmarks"). Over 64 words, under 3 letters, non-ASCII or multi-token, a prefix matches stems only, as before. There are no per-word ticket sets to intersect (0005 built one per word, looking each comment hit up to its ticket). **Text cap** (T-211): a search holds at most 64 words and 2,048 bytes (`store.SearchMaxWords`, `SearchMaxBytes`; words as the tokenizer splits them, so `claim-next` is two and punctuation none: a hyphenated run is one phrase of every word, and 1,023 of them in 2 KiB took 2 s), else `invalid` (400) before any SQL runs. Uncapped, query strings skip the body cap: 20k words took 0.5–0.8 s and failed as `internal` (500) when the any-word fallback stemmed them in one statement (two SQLite variables per word, past the 32,766 limit), and 80k took 14 s. Agents search with 3–10 words (the eval's longest is 10 words, 73 bytes); the headroom is for a pasted error line or a title plus a sentence, since a refusal costs a turn. A whole word's postings are skipped through to the next candidate ticket, but a prefix term (`word*`) still reads the postings of every word it expands to, so a prefix costs what its own matches cost, not what the answer costs; only the output stops at the cap. On 20k tickets / 60k comments a search takes 1–2 ms p50 in memory (two-word prefix 1.1 ms, broad prefix 2.2 ms: 9× and 3× faster than 0005's two indexes). **Accepted trade-off** (Brendan, 2026-11-14): adding or deleting a comment re-tokenizes that ticket's whole comment thread, about 11 µs per KB of thread, so a comment on a ticket with 50 × 2 KB comments takes ~1.3 ms p50 / 2.1 ms p99 in memory instead of ~0.12 / 0.21 ms. In absolute terms that is noise next to the search win; if it ever matters, the route is a debounced background re-index outside the commit (see "Benchmarks": CommentAdd). A hit doesn't say where it matched (that would cost a lookup per hit; read the ticket with `+comments`). The index derives from the `comments` table, not the log, so `qt admin verify` compares comment rows, not the index. No semantic search. Capped at 10,000 matches (`store.SearchCap`, a constant): over the cap a search is refused with `too_broad` (422, hint: add words or a longer prefix), never answered with an arbitrary subset, so results and `total` are complete whenever they are returned. Status/label filters apply in memory after FTS, so a broad term with a narrow filter can still be refused; accepted, and filters are not pushed into SQL. **Relevance and the any-word fallback** (T-71, from the T-70 eval: agents search from memory with four or five words, and 48–60% of their first searches matched nothing): with `q` and no `order`, hits come best first, `order=relevance`, BM25 with a title match weighted as five body or comment matches (`bm25(tickets_fts, 5.0, 1.0, 1.0)`), paging by position in the ranked list. `order=n|-n|priority` still page as before and skip the ranking, which costs ~1.5 µs per hit (a one-word search matching 3k tickets: 1.9 → 6.3 ms). When no ticket has every word of a search of two or more, the same search runs with the words ORed, best first, and the response carries `"match":"any"` (omitted otherwise): `match=` is `all` (never fall back; the web box sends it) or `any` (always OR); absent means every word, then any word. The OR leaves out words in no ticket and words in more than max(a tenth of the tickets, 1,000) (`fallbackCommon`, `fallbackFloor`; counts from migration 0008's `tickets_fts_v`, an `fts5vocab` over `tickets_fts`), keeping the rarest if all are that common: on the eval, dropping them loses no relevance and halves the fallback's tail (a twentieth would save another ~1.8 ms p99 for 2–3 points of first-search success; not worth it). A ranked fallback keeps its best 10,000 rather than refusing as `too_broad`; the every-word path still refuses over the cap. Measured: first search finds the ticket (page 1) 46% → 84% (haiku) and 39% → 95% (sonnet), within three searches 74% → 97% and 64% → 100%; first-search zero hits 48–60% → 0%; the search box is unchanged. Cost: every-word searches p50 0.72 / p99 2.0 ms, fallbacks p50 3.2 / p99 7.5 ms (SQLite scoring every OR match is ~85% of it), against 0.42 / 1.2 ms before; a fallback's page is a full one (~7 KB at the default 50) where a miss used to be 22 bytes and a wasted turn. **Partial matches under every-word ones** (T-131): common words ("who", "what", "show") give a search every-word hits that leave out the better ticket missing one word ("show who is building what" missed T-26, which says "working"). So a ranked search (no `order`, or `order=relevance`; default `match`) of two or more words that fewer than 50 tickets match in full (`store.partialBelow`, the default page) gets the 10 best tickets of that same OR (`partialMax`, BM25, the common words left out as above) appended below them. The response then carries `"match":"any"` and `"every_word":N`, the number of hits (after filters) that lead with every word; `every_word` is omitted when none do, so a fallback reads as before, and both are omitted when the filters keep only every-word hits. The partials are picked before status/label filters, like every search hit. With `order=n`, `-n` or `priority` nothing is appended, because those orders would mix the two kinds. Stop words that don't count toward "every word" were the other candidate: on the eval they moved no case, and they wouldn't find T-26, which lacks "building". Measured (§12 "Search eval"): first search finds the ticket 84% → 86% (haiku) and 95% (sonnet, 341 → 343), and haiku within three 97% → 98%. No found ticket lost or moved. Appending every partial match would have found 13 haiku first searches rather than 9, for about five times the added page. Cost: such searches take p50 2.0 / p99 4.8 ms (a second, ranked `MATCH` that reads 10 rows past the every-word hits), and the median haiku first page grows by 0.9 KB. |
| 10 | UI | None in v1; a web admin (board + list, live over WebSocket) was added afterwards — see §6.6. |

### Additional semantics

- **`changed` never echoes request data.** A write's `changed` reports what
  the client couldn't already know: values the server derived or normalised
  (`status` by name, `priority`, trimmed `assignee`, normalised `labels`,
  resolved `parent`/`depends_on`, `links`). Title, body and `meta` are
  stored as sent (`meta` only compacted), so they appear by name only, e.g.
  `{"id":"T-3","version":4,"changed":{"body":true}}` — a few dozen bytes
  however large the body (T-3). Applies to update, batch update ops and
  advance/complete; create returns only id and version. The
  `ticket.updated` event still carries full values, since stream consumers
  didn't send them.
- **Containers aren't claimable.** A ticket with any open (unsatisfied)
  child is neither `ready` nor returned by `claim_next` — the work is in its
  children. Tracked incrementally like dependencies (`openKids` counter).
- **`ready` is defined by a workspace `ready_status`** (default `todo`), not
  "any todo-category status", so `backlog` tickets aren't ready. The ready
  status must be in the todo category.
- **Claiming never moves a ticket; stages hand off explicitly.** The lease
  is the "being worked on" signal and the status is the stage, so a claimed
  ticket stays in its queue (a leased `todo` ticket *is* in progress).
  `advance` takes an optional `to` naming the target status (any status, as
  transitions are open; the same status is a no-op), so a stage can hand off
  in one call, e.g. `advance(T, to="in_review")` straight from `todo`.
  Auto-moving on claim (T-21) was rejected: it couples lease to status and
  needs derived workflow rules (which column is "start", resuming dropped
  work, triage claims). Orchestration (commander, T-9) drives stage moves
  from the board's own statuses.
- **`advance(hold: true)` moves a ticket and keeps your lease** (T-77). An
  agent that moves a ticket and goes on working it (the commander's move into
  the active column, or a hand-off to a stage it also runs) used to `advance`
  then `claim` again: two calls, and in between the ticket sat unleased in a
  column that is a claim queue, so another agent's `claim_next` could take
  it. With `hold` (HTTP, MCP, batch `advance` ops, `qt advance --hold`) the
  move and a new lease for the caller happen in one transaction, so no
  claim can land in between. Only the current holder may hold, strictly: no
  admin override, so `hold` never takes a ticket. No lease is `invalid`,
  another holder is `lease_held`, both with the hint "you don't hold T-n;
  claim it instead". The new lease keeps the old one's length (heartbeat
  renews by it) and starts a new `acquired_at`, as a claim in the new stage
  would. Claim's readiness checks (blocked, container) don't apply: the
  holder is already working the ticket. A done or cancelled target is
  refused (`invalid`): finished work isn't leased. Advancing to the current
  status stays a no-op and leaves the lease as it is. Events are the
  existing ones in one commit: `ticket.updated`, `lease.released`
  (`status_changed`), `lease.acquired` with the new `status_id`, so replay,
  verify and the web reducer needed no change (the board applies the commit's
  changes in one frame, so the lease doesn't flicker). The response is the
  usual `WriteResult` plus `lease` (holder, status, expires_at). A plain
  advance still releases, so hand-offs to another agent are unchanged.
- **Orchestration is a skill, and the board is its config.** `commander`
  derives its pipeline from `describe_workspace`: the ready status is the
  implementation queue, active statuses with a stage skill (`qa`,
  `review-loop`) are stages, and the first active status without one
  (e.g. `in_progress`) is the *active column*, where a ticket sits while it is
  implemented (team rule; `none` keeps it in the ready status). QA, when
  routed, runs after review, so it probes the code that ships; a board with
  no QA status runs it in the review status. Every
  ticket goes through the commander, which **holds the lease** from before the
  worker is spawned until close-out: its single wait, `watch.sh`, renews the
  leases while it waits on workers and comments, and it makes every
  move (`advance(hold: true)` at each stage it keeps, `complete` after pushing and
  opening the merge request), and re-spawns a dead worker without losing the
  ticket. Workers never touch leases or status; they do one stage and report.
  State lives on the board (leases, plus comments for approved plans and
  outcomes), not in files, and the skills hard-code no
  paths (a test checks this). **Backends are pluggable:** the workflow uses
  only a small set of operations (workspace, start, send, watch, gate, stop,
  list, teardown), and each backend is a `backends/<name>.md` implementing
  them. Herdr was the first; Claude Desktop (T-11) and Orca (T-46) added files
  without touching the workflow. The backend is a personal choice, so it is **detected per session**
  from each backend's preconditions (Herdr: `HERDR_ENV=1`), never set in the
  team's repo; team rules are edited in place in the repo-scoped skill copy.
  A team rule names the **worktree setup** command (any command, or `none`),
  which the commander runs once per new worktree before the first worker; a
  failure stops the ticket. The install interview finds an existing one or
  offers to draft one (idempotent, quiet on success, safe to rerun).
- **One commander for every worker agent; agents are adapters** (T-52 Phase
  C). An OpenCode fork of commander was run on real tickets, then diffed
  against the Claude Code copy: the watchers were identical, half the
  SKILL.md diff was drift (sections the fork never received), and every real
  difference was how a worker agent is launched (model, effort, plan mode),
  gated (plan approval, the move to building), and stopped, plus which
  instruction file it reads. Those don't depend on the backend, so each agent
  is an `agents/<kind>.md` beside SKILL.md (`claude`, `opencode`), and
  SKILL.md stays harness-neutral. Workers run on the commander's own agent
  unless the command names another. One installed copy serves both, since
  OpenCode reads `.claude/skills`. The implement worker starts in its agent's
  real plan mode, verified, because a "plan first" brief is not a gate. The
  shipped skills carry nothing about this repo: they install into any
  repository with a board.
- **`pair` is an implement stage a human steers.** The pairing agent runs
  where the human talks to it, owns its dev stack, and hands the ticket on
  either built (to review, its outcome comment naming `Review BASE`) or
  decided (back to the ready status, with a decision comment). The commander
  offers it at close-out for visible changes and at the plan gate for
  problems without a clear solution. Started by a human, the pairing agent
  claims and moves the ticket itself, and the commander picks it up again
  from either end. Started by the commander, it works like every other stage
  worker (T-167): the commander keeps the lease and makes every move, and
  the agent, at hand-on, sends `Pairing done on T-n (comment N)` to the
  commander's address instead of advancing. It isn't watched as a worker,
  since it rests while the human looks.
- **`auto` means the commander decides routine gates** (T-153). Hand-picked
  tickets (`commander T-4 T-7`) are often the hard ones, so their plans go
  to the human with the commander's recommendation. Under `auto`, with ids
  (`commander auto T-4 T-7`, replacing the old `fully auto`) or from the
  queue, the commander approves a plan that does what the ticket asks (with
  feedback where it gets the code wrong), answers what the ticket, comments
  and code settle, and escalates only product decisions those don't settle,
  tickets that rest on something false or can't be done well within their
  scope, plans that don't converge in two rounds, and the always-ask list
  (merging, destructive actions, filing tickets, live schema changes);
  T-154's live QA, on tickets whose gaps weren't flagged, made that bar
  concrete: user data changed past undoing, money, privacy, security or
  legal policy, a new external service or cost, a ticket resting on what
  the system lacks, and a plan far more complex than its ticket implies;
  `with plan review` sends a queue run's plans to the human. In every form
  a gate for the human is a plain message, never a blocking prompt: the
  watch stays armed and the other tickets keep moving. The merge request is
  the human's checkpoint, so its description lists the calls the commander
  made on their behalf. Every user-visible question a plan settles, ruling
  it out of scope included, is such a call: named in the plan comment and
  under the merge request's *Calls made*, so a reasonable assumption is
  still visible.
- **An escalation parks its tickets; a liaison resolves it** (T-154). A
  gate that truly needs the human (the escalation list above) used to hold
  its slot while it waited. Tearing down the worktree would lose the context
  behind the question, and comments are a poor channel for the back and
  forth. The commander now parks the ticket instead. The worktree, the worker
  and its session stay, the lease keeps renewing, and the slot frees. It
  then opens a liaison where the human decides: a fork of the commander's
  own session (Claude Code `--fork-session`, OpenCode `session.fork`) in a
  tab of its workspace. The fork starts with every ticket in flight and
  every approved plan, so one decision can align several tickets. The
  liaison sums up what it found in the tickets and the code, then asks with
  its agent's question tool (Claude Code `AskUserQuestion`, OpenCode
  `question`): the options, its recommendation first, and free text for
  discussion. Only the liaison uses a form; the commander's own session
  keeps to plain messages, so it never blocks. The liaison then posts
  `Decision (by <who>)` on each ticket and relays it to each worker. The
  commander never waits. The backend watcher's parked mode
  reports `RESUMED` when a parked worker starts working again. A new
  decision comment means the ticket is unparked. Without one, the worker was
  only answering the liaison and is parked again. That signal fires only
  while a watcher runs, and `watch.sh` is down whenever the commander
  handles another wake. So before every re-arm the commander also checks the
  parked tickets for new comments, the liaison's included (its watch drops
  them: the liaison shares its identity). A decision no watcher saw still
  unparks the ticket. A ticket whose own open question is caught at intake
  parks too, with no worker yet: the commander claims it so no one else
  starts it, and on the decision starts it as usual, the decision in the
  implement brief. Nothing would wake an idle commander for such a ticket,
  so the liaison, once it has posted and relayed the decision, prompts the
  commander directly; `RESUMED` and the check before each re-arm stay as
  backstops. A parked ticket is in flight: with only parked tickets left,
  the commander keeps watching and waits for the liaisons. The marker is a `hitl`
  label plus one comment. It is not a status, because the work is still
  active and every rule keys off the category. It is not a dependency,
  because nothing is waiting on a ticket. "Blocked" stays derived. The
  commander's lease already keeps everyone else off the ticket, and the
  label is the inbox. No server change was needed; a lease-level primitive
  (e.g. `lease.awaiting`) can replace the convention once its shape
  settles. Answers posted only as board comments are out of scope: the
  watch excludes the commander's own identity, which is the human's. The
  procedure is a section of the commander's SKILL.md, not a reference file:
  parking is core to auto mode, and a separate file cost a resource read
  each time. The skill's line budget (`TestSkillLineBudget`) is 650 for
  that reason. A Claude Code impl worker reads the `skill` skill as the MCP
  resource `skill://skill/SKILL.md`: in plan mode Claude Code asks before
  loading any MCP skill, whatever the allow rules, and that prompt stalled
  a worker in live QA.
- **commander's wait has no clock while nothing is working** (T-200).
  `watch.sh` used to exit with `TIMEOUT` after an hour (`--max 3600`), a
  number left over from when the clock was the heartbeat (T-83). Once
  `qt watch --hold` renewed the leases, that wake carried nothing, yet a
  commander waiting on the human overnight woke every hour to re-arm it,
  each time a full model turn landing just past Claude Code's one-hour
  prompt cache. `--max` now defaults to 2700 (45 minutes) while at least
  one `--worker` is armed, chosen so that wake lands inside Claude Code's
  one-hour prompt cache, and to 0 (none) when there is no worker or only
  `--parked` ones: then every wake is an event
  (comment, worker outcome, lost lease, error). An explicit `--max` always
  wins. The backend watchers get `--max` + 120 under a clock and `--max 0`
  without one. Waiting on the human with no worker working, the commander
  keeps `watch.sh` armed and the lease held, ends its turn, and doesn't
  re-post an unchanged status. Their reply comes as a message, not a board
  event. Releasing instead was rejected: the ticket could be claimed in
  between. A lease that lapses while the machine sleeps is still reported:
  `--hold`'s next renewal fails, within half a lease of waking (Go's timers
  don't count suspend). Other clocks remain only where the harness forces
  one. Codex polls its job every 300 s, so while waiting on the human it
  stops polling and ends its turn. The MCP-only fallback, with no `--hold`,
  wakes every 840 s to heartbeat, under half the 1800 s lease.
- **Outside comments reach the worker through its commander** (T-38). The
  case: Brendan and Fred each run a commander on their own token, and their
  workers share it. Brendan's agent spots that its ticket overlaps Fred's and
  comments on Fred's ticket instead of messaging Fred. Fred's commander keeps
  one bounded background job on the tickets it orchestrates, `qt watch --ids
  <live> --types comment.added --exclude-actor me --once --timeout 14m`, so
  it wakes on Brendan's comment but not on its own or its workers' (one
  token, one principal). It judges whether the comment changes the spec: if
  so it relays it to the live worker, where it takes precedence over the
  body; a "+1" is dropped. A comment that contradicts work already done goes
  to the operator as a gate; the worker never silently reworks. Workers also
  re-read the ticket's comments at checkpoints. The actor filter
  (`exclude_actors`) is a deny-list on the server's watch filter, so MCP-only
  commanders poll `wait_for_changes` with it on every wake. On a board where
  everyone shares one principal, excluding `me` would drop the humans'
  comments too, so the team rule there is to exclude nothing and judge every
  comment. `qt watch` prints every event as one line, `15:04:05 T-12 alice
  <what happened>`: a comment as `commented: <body>` (one line, cut at
  200 runes), a create as `created "Title" (todo, p1)`, an update as the
  changed fields (`updated status=done assignee=bob`); `--json` prints the
  raw events. With `--once` or `--timeout` it exits 0 and prints `(next:
  --since N)` on stderr (with `--once`, N is the delivered event, so a
  second one in the same batch isn't lost). It reconnects from the last
  cursor after a drop, and exits non-zero on `cursor_reset` or when it
  never reached the server (so a dead server isn't a quiet one).
- **CLI output: text by default, the server's JSON with `--json`** (T-76).
  One rule for every `qt` command that prints a server response, so a
  human never gets a JSON blob by accident and a script always knows what
  `--json` gives it. The text is terse (agents read it too) and never
  depends on whether stdout is a terminal. A ticket (`get`, `claim`,
  `ls --fields`) is a header (`T-12 [in_progress] p1 v5 ready  Title`) built
  from whatever fields came back, then one line per set relation, the body
  and the comments. A write is one line: `created T-75`, `T-12 updated:
  status, assignee (v6)` (names from the server's `changed`, never values
  rebuilt from the request), `T-12 → in_review (v6)`, plus `unblocked: …`
  when the server returns it. `qt history` uses `qt watch`'s line format
  with a date. A `qt claim <ids>` that can't lease them all leases none,
  prints why for each, and still exits 0, as before.
- **A local board is the server behind a Unix socket** (T-69). `qt init`
  puts a board in `.cutie/` next to the main checkout's `.git` (gitignored with
  one `.cutie/` line), so a repo needs no server, login or token. Several
  processes share it (concurrent `qt` calls, one `qt mcp` per agent
  session), and opening the engine in each would break the single writer:
  atomic `claim_next`, `seq` and `version` would collide. So the first `qt`
  call starts `qt serve --db`, which serves the unchanged `api.Service`,
  `/v1`, `/mcp` and watch hub on `.cutie/db.sock` (0600) and nothing on TCP;
  every later call and `qt mcp` goes through it, and the engine has no local
  mode. The only server hooks are a registry path option (one id → one
  file; any other id is not_found) and `api.Server.LocalHandler`.
  - *Election:* an flock on `.cutie/db.lock` (Windows: see "Windows
    (T-254)" for it, the detached daemon and the socket's DACL). A daemon that can't take it waits
    while the holder starts or stops, and exits 0 once the socket answers.
    The winner removes a stale socket and opens the db at once, so
    migrations run once per daemon start, under the lock. A db newer than
    the binary is refused ("upgrade qt"); the store now refuses that
    everywhere, which also makes a rolled-back server refuse a newer
    workspace instead of running on it.
  - *Lifecycle:* the CLI asks `GET /local/info` (one ~0.1 ms socket round
    trip); no daemon → start one detached (`Setsid`, logging to
    `.cutie/db.log`); another version → `POST /local/shutdown`, then start its
    own. The socket client re-runs this on a failed dial and redials once,
    so streams and later calls survive the idle exit (15 min with nothing in
    flight, `CUTIE_DAEMON_IDLE`). Only dials are retried: a request that
    reached the daemon is never sent twice. `qt mcp` accepts any daemon
    version: a long-lived session on an old binary and a newer CLI would
    otherwise replace each other's daemon on every call. Two CLIs of
    different versions still do, so keep one `qt` on the PATH.
  - *A daemon follows its file* (T-105): it records the db's device and
    inode when it opens it, and checks with one `stat` on each request and
    on its tick (at most every 2 s). When the file is missing or another one
    (`rm -rf .cutie`, a re-init), it answers `410 board_gone` and exits; the
    CLI waits for it to leave the socket and starts a fresh daemon. Without
    this, a long-path board's runtime-dir socket outlived `rm -rf .cutie` and a
    re-init reached the old daemon. The daemon removes its socket only if
    the path is still its own, so it never unlinks its successor's.
  - *A failed init leaves nothing* (T-105, T-98): if the daemon doesn't
    start or the project can't be created, `qt init` stops the daemon,
    waits for its lock, and removes the board's files and the `.cutie/` it
    made, so a retry starts over instead of finding a half-made board.
  - *Blobs:* the daemon opens `.cutie/blobs/` (see "Blob store" below), which
    the `.cutie/` ignore line covers. A `--db`/`CUTIE_DB` file with another name
    than `db` keeps `<db>.blobs/`, so two boards in one directory never
    share a blob store.
  - *Files* (T-84): every local file lives in `.cutie/` — `db`, `db-wal`,
    `db-shm`, `db.sock`, `db.lock`, `db.log`, `blobs/`, and `make run`'s
    and `make dev`'s workspaces (`run/`, `dev/`). The `qt.` prefix is gone
    because the directory names the owner. When `.cutie/db.sock` is too long
    for a Unix socket (about 104 bytes), the socket goes in
    `/run/user/<uid>/cutie-<uid>/` when that runtime dir exists and is the
    user's own with mode 0700, else `~/.cache/cutie-<uid>/`, under a name
    hashed from the db path, and never the shared temp dir while the user
    has a home (world-writable, and a socket orphaned there isn't tied to
    its board). The choice reads no environment variable (as GnuPG's
    socket dir doesn't): `XDG_RUNTIME_DIR` made a harness that starts
    `qt mcp` without it (Codex) compute a different socket than the shell's
    `qt` and miss its daemon (T-158). On systemd machines the path is the
    one `XDG_RUNTIME_DIR` gave, so a running daemon started with it set
    survives the upgrade. One an older qt started without it (by Codex)
    listens under `~/.cache` and is not found: new processes report the
    lock "held but nothing answers" until it idles out (15 min) or its pid,
    which the error names, is killed. When that path is too long too (no
    runtime dir of the user's own and a HOME over about 65 bytes), `qt` and
    the daemon refuse before dialing or binding, with an error naming the
    path and the fixes (a shorter HOME, a 0700 `/run/user/<uid>`, a shorter
    repo path) rather than `bind: invalid argument` (T-161).
  - *Identity:* no token; the socket's file mode is the boundary and every
    caller is an admin. The actor (lease holder, author, event actor) is
    `X-Cutie-As`, from `--as`, `CUTIE_AS` or `$USER`, so `qt mcp --as impl-7`
    gives an agent session its own leases. `LocalHandler` reads the header
    and puts the actor in a context value that `authenticate` checks first;
    `Handler()`, which `qt serve` gives its TCP listener, never reads
    `X-Cutie-As`, and no request can set a context value, so the header can't
    be spoofed over TCP. A local board has no tokens, sessions or web UI
    (those routes answer `invalid`); the UI is a follow-up.
  - *Why a daemon, not SQLite locking:* the engine's speed and semantics
    come from one in-memory writer per workspace (§7); a per-process engine
    over a shared file would need cross-process cache invalidation, and a
    socket round trip is noise next to process start-up.
- **One resolution chain for the CLI and `qt mcp`** (T-69). First match:
  `--global` (the login), `CUTIE_URL`/`CUTIE_TOKEN` or `CUTIE_DB`, a `.cutie/db` found
  upward from the working directory (a local file wins over the login), the
  login with the repo's project, the login with its default project; nothing
  → offer `qt init` in a terminal, else say to run it (`qt mcp` never
  creates a board). A `.cutie/` with a board's other files but no `db` is an
  error, not a fallback to the login (T-105); an empty `.cutie/`, or one with
  only `make run`'s or `make dev`'s workspaces, is no board. The walk stops at the work tree's top and then tries the
  main checkout (parent of `git rev-parse --git-common-dir`), so a linked
  worktree uses the main checkout's board and a stray `~/.cutie/db` can't
  capture every repo. The login and repo mappings live in the user config
  (`logins` keyed by name with a default, `repos` keyed by identity; shaped
  for several logins, one used today), never in the repo. A repo's identity
  is its origin (or only) remote normalized to `host/path`, so every clone
  and worktree shares a mapping; with no remote, its git common dir.
  Projects are chosen by prefix and never required: the repo's (or login's)
  project is the default for `new` and `batch` creates (T-149) and the filter for `claim`, `ls` and
  `watch`, and `--all-projects` widens it. A local board reads nothing from
  the global config (T-99): the `repos` mapping and the login's default
  project name projects on the login's server, so a local board has no
  default project, `qt init --prefix` picks its ticket prefix, and
  `qt config set project` refuses there (`--global` maps for the login). A branch named after a ticket
  (`t-65-…`) supplies the id to `get`, `claim`, `done`, `advance`,
  `release`, `heartbeat` and `comment`; `qt claim --next` (or any
  claim-next filter) claims the next ticket instead.
- **`qt mcp` is a stdio bridge, and the session's project is a header**
  (T-69). It relays JSON-RPC lines to the resolved board's `/mcp` (the
  daemon's socket, or the login's server with its bearer), so one MCP config
  line works in every repo. It keeps the client's `initialize`, and when the
  server has forgotten the session (daemon idle exit or replacement, server
  restart, the SDK's 30-minute timeout) it opens a new one and retries the
  call once, invisibly to the agent. The repo's project travels as
  `X-Cutie-Project` on the initialize request: the MCP layer resolves it once
  per session and fills it into `create_ticket`, `batch` creates,
  `claim_next` and `query_tickets` when they leave `project` out (`"*"`
  means every project), and says so in the instructions. Rewriting tool
  arguments in the bridge was rejected: the server knows the projects and
  can say when the prefix is stale (then there is no default, rather than a
  broken session). The header grants nothing, so it is honoured on TCP too.
- **`qt watch` waits for states and labels client-side** (T-69). `--until
  ID[:STATUS]` exits 0 when the ticket is in that status (default: any done
  or cancelled status), at once if it already is: one call for "wait for
  T-12". `--label` keeps the events of tickets with the labels; the feed has
  no label filter, so qt reads the matching set once and keeps it current
  from each event's labels (`ticket.created` carries them, `ticket.updated`
  carries the full new list). Both read state first, so the stream starts
  from the cursor taken before that read. With a default project the watch
  is filtered to it unless `--ids`, `--project` or `--all-projects`.
- **Skills install over MCP, and upgrades are merged by the agent.**
  (Superseded by *Skills served over MCP (T-139)*.) Most hosted users have only an MCP URL and a token, so the server serves the
  embedded skills (`get_skills`, the `install-skills` prompt, `GET
  /v1/skills`), rendered by the same code as `qt skill install` and stamped
  with the server's version. Customisation stays in files: a repo-scoped
  install is the team's copy and is edited in place (no TEAM.md, no
  server-side settings). `get_skills` takes the installed stamps and answers
  per skill: new / current (omitted) / outdated (resend with files) / update
  / merge / newer. For `merge`, the agent merges the team's edits into the
  returned files, keeping their stamp, so the result reads modified but
  current, the same as `qt skill install --merged`. Files travel as raw text
  blocks, not JSON strings, so the agent copies them verbatim.
- **get_skills is two steps: the procedure, then files per skill** (T-85).
  (Superseded by *Skills served over MCP (T-139)*.) One call returning every skill's files was ~82 KB, over Claude Code's MCP
  result limit: the client spilled it to a file, and an agent scripting the
  extraction never read the `how` (and skipped the repo tailoring interview).
  A call naming no skills, or several, returns only the states, file paths and
  the full `how` (~4 KB). Naming exactly one skill returns its files and a
  short `how`; no flag, since asking for one skill means wanting it. The `how`
  prefers `qt skill install` when the CLI is present (byte-exact, no
  transcribing), then a re-check with the new stamps catches a qt whose
  embedded copy differs from the server's. A test keeps the planning call
  under 8 KB with no file blocks: that is the invariant. A skill's files
  result may exceed a client's inline limit (Claude Code saves results over
  50,000 characters to a file; commander's is ~52k) and that is expected:
  the agent has read the procedure by then, and the short `how` says to
  extract the blocks from the saved file with a script, not retype them.
  Skills are never split to fit a delivery limit; T-86's SKILL.md line
  budget guards their size.
- **install-skills asks which harness, then its skills directory** (T-88).
  (Superseded by *Skills served over MCP (T-139)*.) OpenCode discovers `.claude/skills` as a compatibility source, so an
  install shaped for Claude Code silently served OpenCode too: an agent
  running install-skills inside OpenCode read "current" from `.claude/skills`
  and stopped, never offering OpenCode's own directories. The fix speaks in
  harnesses, not in OpenCode: the `how`, the tool description and the prompt
  tell the agent to ask the user which harness(s) will load the skills
  (Claude Code, OpenCode, etc.) and install into that harness's skills
  directory, keeping the directories as parenthetical facts (`.claude/skills`
  is shared — both read it; OpenCode's own are `.opencode/skills` and
  `~/.config/opencode/skills`, and win over the shared one for the same
  skill, so one directory or the other, never both; a harness not named
  there, wherever its docs say). The state check is per directory — a skill
  current in one is still new in another, and stamps from another directory
  are never evidence — and a planning call with nothing to do returns a
  short `how` instead of `{}` so the `install-skills` prompt has no dead
  end.
- **Hand-picked claims are `claim(ids)`, all or none** (T-28, replacing T-5's
  `ids` filter on `claim_next`). The filter leased only the most urgent
  claimable id, which surprised people: `claim_next(ids=[T-9,T-14])` reads as
  "claim these". Hand-picking is mostly done by orchestrators that want
  exactly the tickets they named, so `claim` (`POST /v1/tickets/claim`
  `{ids, ttl}`, MCP `claim`, `qt claim T-9 T-14`) leases every named ticket
  in one transaction, or none. All or none means a refusal leaves no partial
  leases to clean up. The result is `{"tickets":[...]}` in the order named,
  each with the same view as `claim_next`, or
  `{"why":{"T-9":"blocked by T-5"}}` listing only the ids that can't be
  claimed (not found, `status X (finished)` for done/cancelled, leased by
  whom until when, blocked by which open deps, has open children). A ticket
  is claimed in place, whatever its status, because claims never move tickets
  (T-21, T-25). A stage hand-off is therefore `advance` then `claim([T])`
  by the next stage, with no status filter to get wrong (an agent keeping
  the ticket uses `advance(hold: true)` instead, T-77). A ticket you already lease is refused
  too, the same as `claim_next` skips leased tickets: `heartbeat` renews it.
  Empty `ids` is `invalid`, at most 100 are allowed, and repeated ids count
  once. `claim_next` takes no `ids` and is again only "the next ticket from a
  queue". `batch` has no `claim` op: a claim is already one all-or-nothing
  transaction, and nothing needs claims mixed with other writes (`claim_next`
  isn't in batch either).
- **A lease's window is `renewed_at`..`expires_at`.** `renewed_at` is the
  last claim or heartbeat (`acquired_at` keeps the original claim). It is
  not in the `lease.*` payloads: the op stamps it with the instant it emits,
  which is the event's `ts`, so replay and the `/v1/ws` client take it from
  there. It is in the snapshot/stream lease (`BoardLease`) so the board's
  lease bar drains over the real TTL (skills use 30–60 min leases, not the
  5-minute default); the agent-facing lease view stays `{holder, status,
  expires_at}`. The snapshot's old `lease_ttl` (the default TTL the UI
  guessed with) is gone.
- **A heartbeat renews by the lease's own length and takes no TTL.** Only the
  claim (`ttl_seconds` / `ttl`) sets how long a lease is; `heartbeat` sets
  `expires_at = now + length` (T-34). The length is derived, not stored: the
  claim sets `expires_at − renewed_at` to its TTL and every heartbeat keeps
  that difference, so it survives replay and a reload from the `leases` table
  with no schema or event change. It used to reset to the 5-minute default
  unless every heartbeat repeated the claim's TTL, which silently cut long
  leases short; heartbeat's TTL parameter is gone from the engine op, HTTP
  (no body; a `ttl` is the usual unknown-field error), MCP and `qt heartbeat`.
- **An open ticket is `/tickets/T-n`** (T-232: the side panel too, not only
  the full view). The web UI's side panel and full view (a large overlay
  over the board) share one component and one selection (`board.open` plus
  `board.view`). Opened in the app, the ticket is a SvelteKit shallow route
  (`pushState`) with the mode in page state (`{ticket, view}`): the view
  stays mounted behind it. Opening pushes one history entry; switching
  tickets or panel ↔ full replaces it, so Back always closes the ticket.
  Switching view (board, list, graph, agents) with the panel open carries
  the panel over the new view, pushed anew. The URL keeps the view's query
  string. Loaded fresh (a shared link or a reload), `/tickets/[id]` is a
  real route that draws the last board/list view (`cutie.lastView` in
  `localStorage`) behind the full view, since a link has no panel to
  restore, and closing goes to that view. The panel's width is a viewport
  fraction in `localStorage` (`cutie.panelWidth`).
- **A view's filters travel as a query string; a shared link never touches
  the viewer's saved filters** (T-233). Copy link (filter bar; the phone's
  Filters sheet) copies the view's path with its filters
  (`web/src/lib/share.ts`): `project` (prefix), `q`, `labels` (names, comma
  joined), `assignee` (principal, `-` for unassigned), `reporter` (the
  selected principal; "reported by me" becomes the sharer's, since "me" would
  mean the recipient), `priority`, `epic` (ticket id), `hide_epics=1`, and
  `sort` only from the list. Defaults
  are left out; `:` `,` `/` stay readable. Opening a URL with any of those
  keys enters **shared-filters mode** (`board.shared`): the link is the whole
  state (what it leaves out is at its default), values this workspace lacks
  are dropped with one toast naming them, and a banner says "Shared filters,
  not saved to your board · Keep these · ✕". In the mode, `saveFilters()` and
  the project's `localStorage` write are skipped; edits rewrite the query
  string in place (a replacing `goto`, or `replaceState` over a shallow
  ticket, so Back and closing a ticket keep the edits); board/list/graph/
  agents links, `b`/`l`/`g`/`a` and the palette carry it (`board.viewHref`),
  and so does Settings' URL, so only ✕ or Keep these end the mode. A mode
  with every filter clear keeps `?shared=1`, so `x` doesn't turn the URL into
  the viewer's own board. ✕ goes to the bare path and restores the saved
  filters and project; Keep these saves the shared ones (a reporter other
  than me is saved as `reporter`) and goes to the bare path. A bare URL is
  always the viewer's own filters, except Settings', which has none: a bare
  `/settings` (its links are bare) keeps the mode. The URL is read at load
  and in `onNavigate` (before the page updates, never on a shallow route), so
  the rewrite never races the read. Not chosen: dropping the query string on
  navigation (an implicit exit, and a view switch would lose the shared
  filters), and a full-screen dialog with a second copy of the board (a
  second filter store and render for no gain over the banner).
- **Title and description edits save only on Save** (T-59). Blur neither
  saves nor discards; Esc cancels, ⌘/Ctrl+Enter saves (Enter too for the
  title). The draft lives in memory per ticket and field for the browser
  session (`web/src/lib/drafts.svelte.ts`), so it survives switching tickets,
  panel ↔ full view and closing, and is marked "Unsaved draft" in the field
  and with a pencil on the ticket's card and list row. A save still goes
  through the optimistic `patch` with the current version; if it fails
  (`version_conflict`), the draft comes back, and a value changed elsewhere
  while drafting is shown beside it, never clobbered. Leaving a ticket with
  a draft toasts; sign-out asks before discarding drafts. (T-67 made the
  drafts persistent; see below.)
- **Drafts survive a reload** (T-67). Title and description edits, the
  comment being written (per ticket) and the Create ticket form are kept in
  `localStorage` (`web/src/lib/stash.ts`), one key per draft:
  `cutie.draft:<workspace>:<principal>:<form>`, with forms `new-ticket`,
  `comment:<id>` and `edit:<id>:title|body`. They're keyed by ticket id,
  because the UI's ticket numbers are interned per page load. Writes are
  debounced 300 ms and flushed on `pagehide`. An edit draft stores its
  **base** (the field's value when editing began) and is compared **by field,
  never by version** (agents bump versions constantly):
  - On return, an unchanged field reopens in edit mode, marked "Unsaved draft
    · from <time>".
  - A changed field shows the saved value with a banner (Review · Discard).
    Review puts the draft beside the current value with a prefix/suffix line
    diff of base → current, and offers Replace with my version, Edit my
    version (re-bases) and Discard.
  - Save sends only while the field still holds the base. If the field
    changed during the session, the button becomes an explicit Replace, and
    Enter doesn't overwrite.

  Housekeeping:
  - Edit drafts expire after 7 days, create and comment drafts after 30.
    Drafts of deleted tickets are dropped at boot.
  - A draft over 512 Ki characters, or one storage refuses, stays in memory
    only and says so. `beforeunload` now fires only for such drafts.
  - Sign-out clears the principal's stored drafts; an expired session keeps
    them.
  - Two tabs on one draft: the last write wins (no `storage`-event sync).
- **Epics in the web UI are a convention, not a concept** (T-17). An epic is
  a ticket with children; a container is one with an unsatisfied child,
  which the engine refuses to claim. The board store derives a parent →
  children index, each epic's progress over its descendant leaves by
  category, and a dependents index, once per applied batch; nothing is
  stored or sent. Epic cards show progress in place of labels and "not
  claimable" only while they are containers (a leased epic shows its
  lease); a child's card leaves the epic out so its labels fit (T-234):
  the panel, the list row's epic chip and the epic filter show it. The
  panel shows the parent chain, edits the parent (writers), and for an
  epic lists its **Plan** in the same waves `get_plan` returns: all open
  descendants, layered by open dependencies inside the set, ordered by id,
  done ones set aside. A Plan
  row's "Ready" is the engine's: claimable (not done, not leased, no open
  dependency, no open child) and in the workspace's ready status, which the
  UI resolves to an id from `GET /v1/vocabulary` right after the snapshot
  and then follows through `settings.updated`. A column header's "ready" count means
  claimable in that column's own status. The board and list filter to one
  epic's subtree, and can hide the epics themselves.
- **The graph view is a read-only picture of the same store** (T-19,
  `/graph`). Tickets are cards, `depends_on` arrows point from a dependent
  at its prerequisite (prerequisites sit to the left), and `parent` is containment: an open epic is a tray around
  its children, nested trays for nested epics, and a collapsed epic is one
  card that keeps every arrow into or out of its subtree. Arrows always join
  cards, never a tray's border; a dependency of an open epic itself joins
  its tray's header, which stands for the epic's ticket (a parent's
  dependencies don't block its children, so they are not fanned out to
  them). An arrow is "met" once its prerequisite's status satisfies
  dependencies (done, or a `satisfies_deps` status). The layout is hand-rolled (no ELK): inside
  each tray, siblings are layered by the dependencies between them (so
  parallel work shares a column), then trays are placed the same way one
  level up; arrows cross intermediate columns level, through the nearest
  gap. It runs in a web worker, only when the visible set's structure
  changes (ids, parents, dependencies, open/done, priority), at most every
  300 ms, and tweens to the new positions; leases and status names
  re-render without a re-layout. The board's filters apply; done work is
  hidden by default; "show backlog" (on by default, offered only when the
  workspace has one) hides the todo statuses ordered before the ready
  status, the same way; "show only its chain" narrows to one ticket's
  dependency chain. Past 800 tickets it draws the most urgent 800 in claim
  order and says so, and cards off screen are not in the DOM. Epics open to
  two levels by default, counted from the epic in scope when the graph is
  filtered to one. Show done, show backlog, open levels and longest chain
  are remembered in the browser (localStorage); focus, scope and per-epic
  open/closed choices are not. Nothing is editable from the graph in v1.
- **Pinned labels are one person's quick filters, kept in the browser**
  (T-65). The label list is just the distinct label names, with no label
  entity to carry a flag, and a pin is view state like the graph options, so
  the server never sees it. That means no API, MCP or schema change.
  - **Storage:** `localStorage['cutie.pinnedLabels']` holds
    `{workspace: [names]}`, in pin order. It is keyed by workspace because
    labels belong to one, and by name because the UI's label ids are
    interned per page load. Tabs sync through the `storage` event.
  - **Where to pin:** a pin toggle on each row of the ticket view's label
    picker, or on each row of Settings → Labels, which says pins are yours,
    in this browser only. Read-only tokens can pin too.
  - **The row:** pins show as a row of chips under the header and filter bar
    on board, list, graph and `/tickets/<id>`. There is no row when nothing
    is pinned, and it wraps rather than hiding pins.
  - **What a chip does:** it toggles its label in the board's label filter,
    the same state as the Labels menu (which marks pinned labels with a pin
    and keeps its order), so the two always agree.
  - **A missing label:** a pin whose label isn't in the workspace is hidden
    but kept, and Settings lists it greyed after the labels, pinned, so it
    can be unpinned.
  - **Out of scope:** tagging tickets in one click from a card. Labels are
    still added in the ticket's picker. A workspace-wide pin set
    (`settings.pinned_labels`, which could also feed the MCP's "known labels")
    was considered and not taken.
- **The build is visible in the UI.** `qt` and the web bundle are both
  stamped with the short git commit at build time (`-ldflags -X
  main.version`, Vite `define __CUTIE_VERSION__`; `dev` without git info).
  `/v1/snapshot` carries the server's `version`, which the UI shows; a UI
  bundle from a different known build than the server is flagged so a
  stale tab gets reloaded.
- **Strict input.** Unknown JSON fields are rejected (HTTP and batch ops),
  so agent typos like `depends` for `depends_on` fail loudly. So is a
  malformed query string (a bad `%` escape, a `;` separator) on every route:
  400 `invalid`, where Go's `r.URL.Query()`
  would drop the pair and widen the filter or reset `since` (T-51). So is
  a query parameter the route doesn't declare in the route table (the
  OpenAPI spec's list): `labels=` for `label=` would otherwise return the
  whole board. The error names it and the hint lists the known ones; only
  `GET /v1/oauth/authorize` ignores unknown ones, as OAuth requires (T-229). A
  request body is one JSON value: anything after it but whitespace is 400
  `invalid` (`trailing data`), not silently dropped (T-62).
- **The label list filters by pattern** (T-47).
  `GET /v1/labels?in=sprint:*&in=area:*&not_in=found-in:*` takes repeatable
  (or comma-list) `in` / `not_in` patterns: an exact name, `key:*` for any
  value of a key (the same rule `query_tickets` uses, shared in
  `engine/labels.go`), or a trailing `*` for a plain prefix (`spr*`; a bare
  `*` is everything). Patterns are normalised like labels. `in` keeps labels
  matching any pattern (absent: all); `not_in` then drops any match, so it
  wins on overlap. Counts and the response shape are unchanged, and no match
  is `{"labels":[]}`. An empty pattern, a `*` anywhere but the end, a
  malformed query string (a bad `%` escape or a `;`) or any other query
  parameter is `invalid`; the filtering runs outside the workspace read
  lock. `query_tickets` is unchanged: its
  label filter still takes exact names and `key:*` only. The read-only MCP
  tool `list_labels(in, not_in)` (T-48) takes the same patterns through the
  same service path (`Service.Labels`); the CLI doesn't expose them yet.
- **Projects (T-50).** An epic is the time-boxed unit of work; a project is
  the permanent container that owns a ticket id prefix. A workspace has any
  number of projects, flat. Each owns a prefix (a letter, then letters or
  digits, at most 10; case-insensitive, stored upper case) and numbers its
  tickets independently (`AUTH-1`, `OPS-1`, ...). A ticket's project is fixed
  at creation; moving one means recreating it. Statuses, labels and
  permissions stay workspace-level, and `parent`, `depends_on` and `links`
  may cross projects (same workspace only): scheduling treats them like any
  other edge, so a dependency on another project's open ticket blocks
  `claim_next`.
  - **Model.** The internal number `n` stays the workspace-wide dense handle
    behind every bitmap, slice and table key; each ticket also has
    `(project, num)`, and its id is `prefix-num`. Because the prefix names
    the project, payloads, views and `WriteResult` carry no project field.
    Ids resolve through the state in O(1) (prefix → project → num → `n`).
    `events` has an `id` column, since the number alone no longer names a
    ticket and a deleted ticket's id must still read back.
  - **No default prefix.** A new workspace has no projects, and a create is
    refused (`invalid`, hint: an admin creates one in Settings, with `POST
    /v1/projects` or `qt project add PREFIX name`). Every project comes from
    a `project.created` event; replay never makes one, so a `ticket.created`
    whose prefix names no project is an error. Migrations 0003 and 0004 are
    schema only (T-55): data from before projects is not migrated, so wipe
    such a workspace rather than upgrade it. Prod's one pre-projects log was
    rewritten to start with a real `project.created` (T-54).
  - **Rules.** With exactly one project, `project` is optional on create;
    with several every create (each batch create op too) must name one, or
    it is `invalid` with the prefixes listed. There is no inheritance from
    the parent. A bare number (`12`) resolves only when there is one
    project; otherwise it is `invalid`. A prefix can change only while the
    project has issued no ids (ids are never reused or renamed); the name
    can always change. A name is 1-64 characters of display text (the
    shared rule under "Agent identity on leases", T-212), since the MCP
    instructions and tool descriptions render it. Only a project that has
    issued no ids, and not the last one, can be deleted (`in_use`
    otherwise); nothing cascades.
  - **API.** `GET /v1/projects`; admin `POST /v1/projects`, `PATCH` and
    `DELETE /v1/projects/{prefix}`; events `project.created` / `.updated` /
    `.deleted` (by id, with prefix and name). The `project` filter (a
    prefix; absent = every project) is on `claim_next`, `query_tickets`
    (`ready` included) and the change feeds (`/v1/changes`, `/v1/watch`,
    `wait_for_changes`), where it matches the event id's prefix. `get_plan`
    has none: the root already scopes a plan. There are no MCP tools for
    project admin, as for statuses; MCP instructions list the projects only
    when there are several (and say so when there are none). CLI: `qt
    project ls`, `qt project add`, `--project` on `claim`, `ls`, `new` and
    `watch`.
  - **Web UI.** The left rail is the project navigator (all projects, then
    one badge per prefix; "+" for admins) and the Board/List/Graph switcher
    stays in the TopBar. The project in view is remembered per browser and
    scopes the views and column counts. An empty workspace shows admins a
    "Create your first project" form and others that an admin must. Settings
    adds, renames and deletes projects. In the graph, with one project in
    view, another project's direct prerequisites and dependents are drawn as
    dashed stub cards (one hop, no trays) with real edges, so a
    cross-project dependency doesn't vanish with the filter.

- **Reads may run up to one group commit ahead of durability.** Readers see
  memory, which is updated just before the batch commits. Anything an agent
  acts on (claim, CAS write, complete) is only returned after commit, and
  watch/changes only ever deliver committed events.

- **Deleting tickets and comments** (tickets: admin only, and cancelling is
  the normal way to drop work; comments: the author or an admin).
  `DELETE /v1/tickets/{id}?if_version=N` (or If-Match), MCP `delete_ticket`, `qt rm T-n` (prompts; `--yes` skips). The event
  `ticket.deleted {version}` removes the ticket from every projection (row,
  FTS, its comments, indexes). The log keeps its earlier events, title and
  body included: this removes it from the board and is not erasure.
  `ticket_history` on a deleted id is `not_found`. **CAS is mandatory**
  (missing `if_version` is `invalid`). **Refused** (409), in this order: a
  lease held by another principal (`lease_held`, even for an admin), any child
  open or closed (`in_use` + `children`), any dependent not done or cancelled
  (`in_use` + `dependents`). There is no cascade. In the same command, edges
  into the ticket are stripped first as ordinary `ticket.updated` events
  (version bumps): `depends_on` from done/cancelled dependents, and links from
  any ticket, because links carry no scheduling meaning and never block. A
  lease the caller holds ends with `lease.released reason:"deleted"`. **Ids
  are never reused:** the next id is `max(events.ticket)+1` on load (the log,
  not the surviving rows), tracked in memory as `nextTicket`. No migration is
  needed. Comments: `DELETE /v1/tickets/{id}/comments/{comment}`, MCP
  `delete_comment`, `qt comment rm T-n N`, event `comment.deleted
  {comment}`. **The comment's author (write scope) or an admin** may delete
  it (T-42; T-2 first made it admin only). Agents run on write tokens, and a
  wrong comment they can't take back misleads every agent that reads the
  ticket later; Jira ("Delete Own Comments") and GitHub allow the same. This
  is not a per-record ACL: authorship is already a fact of the log
  (`comment.added`'s actor), and the check is one O(1) lookup, so
  permissions stay coarse. No version bump, and the id is not reused.
  `ticket_history` drops a deleted comment's `comment.added` (the change feed
  still carries it). The writer checks existence and authorship against a
  dense in-memory index: comment id → (ticket, interned author), 8 B per
  comment, loaded from the `comments` table and maintained by replay. A write
  token gets `forbidden` with a hint: cancel instead for a ticket, "only the
  comment's author or an admin can delete it" for someone else's comment.
  MCP `delete_ticket` is registered only for admin sessions, so write-scope
  agents never see it or pay for its description; `delete_comment` is listed
  to every session, like the other write tools. The web UI shows ticket
  delete to admins, and a comment's Delete to its author (write scope) and
  to admins, each behind a confirm. A ticket deleted elsewhere closes its
  open panel or full view.

### Implementation shape (Go)

- **Single writer per tenant** (`engine.Tenant`): drains up to 256 commands,
  applies them under the write lock with an undo journal, commits once,
  then publishes and acks (T-189). A failed commit poisons the tenant; the registry
  reloads it from disk on the next request.
- **Storage:** `mattn/go-sqlite3`, one file per workspace, WAL. Labels,
  deps and links are stored as JSON arrays on the ticket row rather than
  join tables (memory is the index; fewer statements per commit).
  Automatic checkpoints are disabled; a background connection runs PASSIVE
  checkpoints so the writer never pays for one inside a commit.
- **Durability modes** (`qt serve --sync`): `full` (default; fsync per
  group commit, survives power loss) or `normal` (survives a process crash;
  may lose the last few ms on power loss/OS crash).
- **Events are the source of truth.** `qt admin verify` replays the log
  and checks it reproduces the stored projections exactly. Admin tools open
  tenant DBs read-only and refuse a schema that differs from the binary's.
- **Idempotency keys** are scoped to principal + method + path and honoured
  for 24h. The newest 50k per workspace stay in memory; older ones are
  checked on disk, and a failed lookup returns `unavailable` rather than
  re-running the write.
- **MCP sessions** are bound to the token identity (workspace, principal,
  scope) that opened them; another token presenting the session id gets 403.
- **Request bodies are capped at 4 MiB**, on `/v1` and `/mcp` alike. An
  oversized `/v1` body, or an `/mcp` body whose declared length is over the
  cap, gets 400 `invalid` ("request body larger than … bytes"); an `/mcp`
  body with no declared length is cut off at the cap
  (`http.MaxBytesHandler`), so the MCP SDK's read fails rather than
  buffering it. A size cap, not throttling: the largest real MCP call (a
  skill's files for a merge check) is ~50 KB.
- **A ticket body is capped at 512 KiB** (T-66; `engine.MaxBody`, UTF-8
  bytes), down from 1 MiB: a 1 MiB body is ~250k tokens, more than an
  agent's context, so one `get_ticket +body` could break the agent reading
  it. 512 KiB never blocks real content (specs, plans, stack traces); it
  guards against accidental dumps. Over it, create and update get 400
  `invalid` ("body larger than 524288 bytes (512 KiB)", hint "link to large
  logs or files instead"). Comments keep their 64 KiB cap
  (`engine.MaxComment`). Only new writes are checked: replay and
  `qt admin verify` load older, larger bodies. The web UI measures a body's
  UTF-8 length once on Save / Create (never per keystroke) and refuses it
  there, keeping the draft, because the optimistic patch rendered a
  multi-MB body before the server's 400 and froze the tab for minutes. Its
  copy of the limit, `MAX_BODY` in `web/src/lib/limits.ts`, is pinned to
  `engine.MaxBody` by `TestWebBodyLimit`.
- **Backups:** `--backup-dir` writes periodic `VACUUM INTO` snapshots of
  workspaces that changed; the deploy ships them to S3 (in-region).
- **Blob store** (T-81, for attachments, T-13): file bytes never sit in RAM
  whole and never enter the event log. `internal/blob.Store` is the
  contract: `Put(ctx, ws, r) (Info, error)` streams into a new object and
  returns its name with the sha256 (lowercase hex) and size it computed
  while streaming; `Get(ctx, ws, object)` returns an `io.ReadCloser` and the
  size (`blob.ErrNotFound` if absent); `Delete` is idempotent; `Exists`.
  `ws` is the workspace id (the one that names `tenants/<id>.db`). Every
  Put stores a new, immutable object under a random name (32 hex digits,
  128 bits), even for bytes the workspace already holds: **no dedupe**, so
  each object belongs to one attachment and is deleted with it (see
  "Attachments"). A malformed `ws` or object name is `blob.ErrInvalid`. No
  paths, URLs or pre-signed URLs in the contract, so another backend
  implements it unchanged. Callers write the object first and the event
  second, so a crash leaves a stray object, never a dangling reference, and
  the `Tenant` writer never does blob IO. The size cap belongs to the caller
  (T-13). The default backend is `blob.FS`:
  `<data>/blobs/<ws>/<object[:2]>/<object[2:]>` (the fan-out keeps
  directories small), opened by `qt serve` at startup (nothing to
  configure, no extra process or port). For a local board it is
  `.cutie/blobs/`, which the `.cutie/` ignore line already covers. A Put streams into `<ws>/.tmp-*`, fsyncs it, renames it
  to its object path and fsyncs the directory (always, whatever `--sync`
  says, because the referencing event commits after it), so an object path
  only ever holds complete bytes; a crash leaves only a `.tmp-*` file.
  Delete leaves empty shard directories, because removing one would race a
  concurrent Put. `--backup-dir` snapshots cover SQLite only (see
  "Attachments"). The CLI, `qt admin`, qtload and qtchaos open no store.
- **S3 blob store** (T-82): `blob.S3`, the same contract on an
  S3-compatible bucket (AWS SDK for Go v2, the only dependency it adds).
  - *Selection:* `qt serve` picks it only when `AWS_ACCESS_KEY_ID` and
    `AWS_SECRET_ACCESS_KEY` are both set, and neither set means FS. Startup
    fails, with the message naming the setting, when:
    - only one of the two is set;
    - S3 is selected with no `--blob-bucket`/`CUTIE_BLOB_BUCKET`;
    - the SDK resolves no region (common when only `AWS_ENDPOINT_URL` is
      set): set `AWS_REGION`, never a silent default;
    - `--blob-bucket` or `--s3-path-style` is given without the keys,
      because ignoring an S3 setting would be a trap.
  - *Endpoint:* `AWS_ENDPOINT_URL` is config, never the trigger, and is read
    by the SDK like every other `AWS_*`. `--s3-path-style`/`CUTIE_S3_PATH_STYLE=1`
    serves targets that need `<endpoint>/<bucket>`.
  - *Startup checks:* `HeadBucket` runs at startup, so a wrong bucket,
    endpoint or credential fails there and not on the first upload. The
    settings and the bucket are checked before the server listens, so in a
    deploy hand-off (below) a newcomer with a bad S3 setting never reports
    ready and the old server keeps serving. The spool is only created and
    cleared after the writer lock is taken, so a newcomer waiting for the
    lock never deletes the running server's uploads in flight. Creating
    the bucket and its lifecycle policy is the operator's job. The backend,
    bucket and endpoint are logged once, never the secret. Server mode only:
    the local daemon stays on FS.
  - *Keys:* `<ws>/<object[:2]>/<object[2:]>`, as on FS.
  - *Put:* the hash is only known once the body has streamed, so Put spools
    it to `<data>/blobs-spool/.tmp-*` while hashing. It then sends one
    `PutObject` to the new object's key carrying `x-amz-checksum-sha256`,
    so the server refuses bytes that don't match (SeaweedFS: `BadDigest`). PutObject is atomic,
    so a failed or cancelled Put leaves nothing visible, and the spool file
    is always removed (leftovers from a crash are cleared at startup, once
    the server holds the writer lock).
  - *Rejected alternative:* uploading to a staging key and then
    `CopyObject`. It orphans objects on a crash and needs a lifecycle rule
    to clean them up.
  - *Get:* returns the response body, which is **not** an `io.Seeker`
    (FS's `*os.File` is), so T-13's download handler must not assume
    `http.ServeContent`.
  - *Tests:* the backend-agnostic tests are one suite (`testStore` in
    `internal/blob/store_test.go`) that FS and S3 both run. FS keeps its
    file-level tests. The S3 run, plus its key-layout and spool checks,
    needs `CUTIE_TEST_S3_ENDPOINT` (with `CUTIE_TEST_S3_KEY`/`_SECRET`/`_REGION`)
    and skips without it, so `make test` needs no S3.
    `CUTIE_TEST_S3_REQUIRE=1` turns a missing or unreachable endpoint into a
    failure. The test vars are never `AWS_*`, which would switch every
    `qt serve` a test starts to S3. Each test makes its own bucket through
    the API, retrying while the server starts.
  - *CI:* the `test` job runs a `chrislusf/seaweedfs:4.52` service (`weed
    mini`, one process, no config file, which leaves its S3 API open, so the
    key and secret are placeholders) at `http://seaweedfs:8333`, with
    `CUTIE_TEST_S3_REQUIRE=1`. On the Kubernetes executor the service shares
    the pod's localhost (S3 8333, filer 8888, master 9333, volume 9340,
    gRPC +10000). The Go tests bind only ephemeral ports, so nothing
    collides. Garage was rejected for CI because its FROM-scratch image
    needs a config file and a layout/key/bucket bootstrap.
- **Watch:** SSE and long-poll for agents and the CLI; a WebSocket
  (`/v1/ws`, `coder/websocket`) for the web UI, fed by the same hub (§6.6).
- **Web UI:** SvelteKit + shadcn-svelte in `web/`, built into
  `internal/ui/dist` and embedded in `qt`. `cmd/qtsim` seeds realistic
  tickets and runs paced agents for development (`make dev`).
- **The UI smoke suite is a release gate, not a test bed** (T-22, T-60).
  `make test-web` (Playwright, `web/e2e/`, gated in CI) runs every main UI
  interaction once on its happy path against a real `qt serve`, plus failures
  only for conditions pinned on purpose: read-only, reconnect and a refused
  dependency cycle. A new interaction adds one step to the spec for its
  surface, not a new spec; a bug fix adds no UI spec unless it is one of those
  pinned conditions, because its test belongs in Go (engine, API) or the store
  logic. The suite runs fully parallel on one shared server and stays under
  ~30 s, so every spec makes its own tickets and scopes its assertions to
  them. Why: a gate that stays fast keeps being run; depth lives in the Go
  tests, where it is cheap and exact.
- **Storybook is dev-only, with the network mocked** (T-144). `web/src/stories`
  renders the real route components (sign-in, `/device`, `/oauth/authorize`)
  and shared components unchanged; each story sets its API responses with
  msw (`parameters.msw.handlers`, the API's real error envelope, a
  never-resolving response for loading and busy states) and `$app/state`
  through the SvelteKit framework's mocks. Nothing reaches `internal/ui/dist`:
  msw's worker lives in `web/.storybook/public`, not `web/static`, and
  `app.css` keeps the story files out of Tailwind's sources (`@source not`),
  so stories use only classes the app already uses. CI only
  builds it, on merge requests touching `web/`; the test runner, Vitest and
  a11y addons are deferred, so the smoke suite stays the one UI gate. msw is
  held at 2.x, the line msw-storybook-addon documents.
- **OpenAPI is generated, not written.** `internal/api/routes.go` is the one
  route table, a flat `[]route` literal: method, path, handler, scope, and
  the request/response types as zero values (`Body: claimReq{}`). The same
  table registers the handlers, enforces each route's scope in the auth
  middleware before the handler runs (so the documented scope is the
  enforced one), and builds an OpenAPI 3.1 document from the Go types
  (`internal/api/openapi.go`; no framework and no new dependency, so the
  hot path is untouched). Served at `GET /v1/openapi.json` (no auth) and
  committed as `docs/openapi.json`; `make openapi` regenerates it and the
  web UI's `web/src/lib/api/schema.d.ts` (`openapi-typescript`).
  `TestOpenAPIGolden` fails when the file is stale, and
  `TestOpenAPIConformance` calls every documented operation against a real
  server and validates requests and responses against the spec, so a wrong
  response type or an undocumented route fails the build;
  `TestOpenAPIScopes` checks every route refuses lower-scoped tokens and
  pins which routes are admin-only. Mapping follows
  encoding/json: `omitempty` = optional (absent, never null); a pointer
  without it is nullable; `jsonschema:"..."` tags are descriptions and
  `enum:"..."` restricts values. MCP (`/mcp`) is not in the spec.
- **Agent skills are files the user owns, not a plugin.** (Superseded by
  *Skills served over MCP (T-139)*.) Skills encode team
  conventions, so they will be edited. They live in `skills/<name>/`
  (SKILL.md + helpers), are embedded in `qt`, and `qt skill install` writes
  them to `.claude/skills/` (git root) or `~/.claude/skills/`. The installed
  SKILL.md gets a stamp under the Agent Skills `metadata` map:
  `qt_skill_version`, `qt_skill_hash` (sha256 over the files as written,
  stamp removed) and, when there are helpers, `qt_skill_files`. Recomputing
  the hash detects local edits, and comparing it with the embedded skill's
  hash detects upstream changes. Edited skills are never overwritten without
  `--force`, and files dropped upstream are left in place. After a hand
  merge, `install --merged` moves the stamp to the current upstream hash
  without touching content, so the skill stays "modified" but is no longer
  "outdated" until upstream changes again. `qt_skill_files` entries must stay
  inside the skill directory: they must pass `fs.ValidPath`, and all reads
  and writes go through `os.Root`, so a symlink can't escape it. Hashes
  normalise CRLF so `core.autocrlf` checkouts don't read as edits. A stamp
  from a newer semver `qt` is left alone by an older one, so teammates on
  mixed versions don't revert each other's committed skills. Only semver
  release builds can be ordered (`-X main.version`, or the module version
  from `go install …@vX.Y.Z`, or a release `X.Y.Z`); `dev` and
  bare-SHA builds never count as newer. `qt skill diff`
  shows installed → built-in, i.e. exactly what `--force` would change
  (`internal/skills`; small LCS diff, no new dependency).

### Attachments (T-13)

Files on tickets: screenshots, logs, patches, specs. The bytes live in the
blob store above. The engine holds only metadata, which is what the events
carry.

- **Model.** An attachment is `{id, name, size, content_type, sha256,
  author, created_at}`, plus the blob store's `object` name, which is
  in the memory, the table and the `attachment.added` event (so readers
  of the event stream see it; no route takes one), never in ticket
  reads. The engine snapshot's JSON (what `qt admin verify` compares) keeps
  it, so a projection whose object differs from the log fails verify. It is held in memory per ticket, beside tickets and
  leases (about 150 B each), and projected to the `attachments` table
  (migration 0009). `fields=attachments` shows them on a ticket, and so does
  `all`, in lists too, since they cost no store read. Default reads are unchanged. Ids
  count per workspace and are never reused; `kv.next_attachment_id` is
  written only by a batch that adds one. Limits: name 1–255 bytes, no `/`,
  `\` or control characters; 1,000 per ticket; 100 MiB per file; no
  workspace quota.
- **Events.** `attachment.added` carries `{attachment, name, size,
  content_type, sha256, object}`, with the uploader as actor and created_at as ts.
  `attachment.removed` carries `{attachment}`. Neither bumps the ticket's
  version, as with comments and leases. `ticket.deleted` drops the ticket's
  attachments. `qt admin verify` covers them through the state snapshot.
- **Removing deletes the object.** Each attachment owns its stored object
  (no dedupe), so removing an attachment deletes its object, and deleting a
  ticket deletes those of all its attachments. The engine hands the
  orphaned objects back in the command's result; `Service.Write` deletes
  them once the `attachment.removed` / `ticket.deleted` event has
  committed, in the request and never in the `Tenant` writer. Event first,
  delete second: a crash in between leaves a stray object, never a
  dangling reference. The deletes run synchronously (a slow store slows
  that request, not others), a client hanging up doesn't stop them, and a
  failed delete is logged and leaves a stray. An idempotent replay deletes
  nothing. Any write token may remove any attachment (coarse permissions).
  - *Why no dedupe:* with shared, content-addressed blobs, GC had to be
    mark-and-sweep with a grace period, and that races: remove A (an old
    blob), upload identical bytes as B (the Put dedupes and writes nothing,
    so the blob stays old), and a sweep whose live set predates B's event
    deletes B's bytes. Closing that needs a touch on every dedupe hit (S3
    can't without a copy) or a lock against the sweep, all to save space on
    identical files in one workspace, which is rare and is mostly an
    attachment moving between tickets, exactly when the race bites.
  - *Stray objects* come from a crash between commit and delete, an upload
    whose event never committed (a crash, a deploy hand-off cut-off), and a
    Put cut off mid-stream (only a `.tmp-*` or spool file). They are rare
    and harmless. Sweeping them is race-free, because no object is ever
    reused: that is T-107, an optional janitor. An upload the engine
    refuses (a `*model.Error`, such as the per-ticket cap) or that replays
    an earlier one (a repeated signed URL) deletes its fresh object at
    once; a cancelled request or a closed tenant might still commit, so its
    object stays.
- **Upload: one step, always through us.** `PUT
  /v1/tickets/{id}/attachments?name=` with the raw body (`curl -T`), on
  both backends. There are no direct-to-S3 uploads, so the request that
  carries the bytes is the one that writes the event.
  - It checks the ticket first, streams the body into `blob.Store.Put`,
    then records the attachment. Object first, event second, so a crash
    leaves a stray object, never a dangling reference.
  - The 100 MiB cap applies to the body itself. A declared oversize
    `Content-Length` is refused unread. Otherwise a counting reader fails
    the Put the moment the body passes the cap, so nothing over it is ever
    stored (S3's spool included). Both give 413 `too_large` with a hint.
    The 4 MiB JSON cap never applies (the route doesn't decode JSON).
  - `Idempotency-Key` makes a retry the same attachment.
  - The content type is the request's `Content-Type`, unless it is curl's
    form default or not a `type/subtype`. Otherwise it is guessed from the
    name's extension, else `application/octet-stream`. A type passed to
    `attach_file` is treated the same way.
  - **Deploy hand-off (T-79):** request contexts are cancelled about a
    second after the old server starts shutting down, so an upload still
    streaming then is cut off. The client retries against the new server,
    and the partial upload (a spool or `.tmp-*` file) is a stray for T-107.
- **Download.** `GET /v1/tickets/{id}/attachments/{attachment}` works
  with read scope, and the session cookie works, so the web UI links to it
  directly.
  - `serveBlob` (`internal/api/attach.go`) is the only place that decides
    how bytes reach the client. A seekable reader (FS) gets
    `http.ServeContent`, with Range and If-None-Match. Anything else (S3's
    network stream) is streamed whole with `Content-Length`. Making S3
    downloads redirect to a pre-signed GET changes only that function.
  - Every download is `Content-Disposition: attachment` (RFC 2231 file
    name), `X-Content-Type-Options: nosniff` and `Content-Security-Policy:
    sandbox; default-src 'none'`, so an uploaded HTML file can't run on our
    origin. A JavaScript type is sent as `text/plain` (the metadata keeps
    the uploaded type), so no browser runs an upload as a script either:
    the web app's CSP allows same-origin scripts (T-214). `ETag` is the
    sha256 and caching is `private, immutable`.
- **Signed URLs (MCP).** An MCP agent doesn't know its token, and MCP
  doesn't carry bytes.
  - `attach_file` returns a URL that plain `curl -T <file> <url>` can PUT
    to. `get_attachment` returns one to GET.
  - A URL is `/v1/signed/v1.<payload>.<HMAC-SHA256>`. The payload binds the
    method, workspace, ticket (plus the attachment, for a download), the
    principal that asked, the file name and content type (upload) and an
    expiry 10 minutes out. The URL is the authorisation, and the upload is
    attributed to that principal.
  - *Single use:* an upload URL's nonce is the engine's idempotency key, so
    a repeated PUT (a retry) returns the first upload's result instead of
    adding another attachment. The idempotency TTL (24 h) outlives the URL.
    Download URLs are expiry-only: re-reading is harmless, and agents
    reading an attached log is the use case.
  - *Address:* the scheme and host come from the MCP session's initialize
    request (`X-Forwarded-Proto` is trusted as the cookie's `Secure` flag
    trusts it, and proxies must preserve `Host`). So the URL is the address
    the agent already reaches, and there is no public-URL setting.
  - *Key:* 32 random bytes in the control DB's `keys` table (name
    `signing`), created on first use with `INSERT OR IGNORE`, so servers
    sharing a data dir in a hand-off agree. It is read on each use, with no
    cache. To rotate it, delete the row: a new key is made on next use, and
    every outstanding URL (at most 10 minutes old) fails with `unauthorized`.
    There is no rotate command. Anyone who can read the key can already read
    every board and token hash in the same database.
  - Revoking the token that asked for a URL doesn't revoke the URL; the
    10-minute expiry bounds it.
  - *Local boards* have no control DB and listen only on a Unix socket, so
    the tools return the command to run instead (`qt attachment add T-1 FILE
    --name … --as <session actor>`, `qt attachment get T-1 3 -o FILE`), after checking
    the ticket (and attachment) exist.
- **CLI.** `qt attachment add [id] <file>` (or `-` with `--name` for
  stdin) and `qt attachment get [id] <n> [-o file]` use the normal token and
  stream both ways; `qt attachment ls [id]` and `qt attachment rm [id] <n>`
  list and remove.
  Downloads always go to the server.
- **Backups carry metadata only.** `--backup-dir` snapshots have the
  attachment rows and events, never the bytes. Downloads go to the server.
  - *Restore caveat:* removing an attachment deletes its bytes at once, so
    restoring a backup taken before the removal brings the attachment back
    without them. Its download is a clear 404 ("attachment N's file is
    missing from the blob store"); remove it and attach the file again.

### URL links (T-103)

A ticket's merge request used to live only in the commander's close-out
comment, so finding it cost a turn of comment reading. A link may now point
at a URL instead of a ticket, so the MR is one `fields=links` away.

- **Shape.** A link is `{type, id}` or `{type, url}`, exactly one of the two;
  both or neither is `invalid` with a hint. Any type may carry a URL; `mr`
  is the convention for a merge/pull request. Only absolute `http`/`https`
  URLs with a host, at most 2048 bytes. At most 256 links per ticket.
  Duplicates (same type and target) collapse to the first, ticket links
  included.
- **No MR state.** Nothing about the MR (open, merged, pipeline) is stored:
  the provider owns that, and "merged" shows up as the ticket's status
  (T-102: `qt done --merged` from the team's CI). Links still carry no
  scheduling meaning.
- **`add_links` / `remove_links`** on update (REST, batch, MCP
  `update_ticket`; CLI `qt edit --add-link/--rm-link TYPE=TARGET`, `qt new
  --link`), like `add_labels`. `links` still replaces the list; then adds
  apply, then removes, matched by type and id or url. Recording an MR is
  one call with no read-modify-write and no `if_version`, and re-adding an
  existing link is a no-op (no version bump). No server code adds links
  itself: the commander records the MR when it opens it.
- **Storage: no migration.** `model.Link` gained `url` beside `target`
  (both `omitempty`) in the existing JSON `tickets.links` column, so old
  rows and old events decode unchanged. `ticket.created`/`ticket.updated`
  carry URL links as `{type, url}`; replay keeps the URL and resolves ids as
  before. Deleting a ticket strips ticket links into it; URL links stay.
- **Web UI.** Display only, since the UI has never edited links. Ticket
  detail shows a Links field (URLs open in a new tab, ticket links open the
  ticket). Attachments and links load in one
  `GET /v1/tickets/{id}?fields=attachments,links` that re-runs on each
  change to the open ticket. Links stay out of the board snapshot.

### CLI command tree (T-113)

`qt` grew one top-level command at a time; T-113 gave it a hierarchy.

- **The hot path stays flat and unchanged:** `claim`, `get`, `ls`, `new`,
  `edit`, `advance`, `done`, `release`, `heartbeat`, `plan`, `history`,
  `batch`, `watch`, `rm` (a ticket only) and `comment [id] <text>`. Agents
  pay per token and per turn, so these never gain a `ticket` prefix.
- **Everything else is noun, then verb**, with one verb set: `ls`, `add`,
  `rm`, `get` (for an attachment, download), `show`, `set`/`unset`.
  - Ticket parts: `comment add|rm`, `attachment add|get|ls|rm`. The ticket
    comes first and defaults from the branch name.
  - Workspace: `project ls|add`, `label ls`, `status ls`,
    `workspace show|stats`.
  - Setup: `init`, `auth login|logout|status`, `config`, `skill
    ls|show|install|diff`, `sync`, `mcp`.
  - Server: `serve`, `admin workspace ls|add`, `admin token ls|add|rm`,
    `admin invite ls|add|rm` (T-120), `admin verify|backup|healthcheck`.
- `qt --help` shows these as five cobra groups: Ticket work, Ticket parts,
  Workspace, Setup and Server.
- **Cut over at once, no aliases.** The old forms are gone: `attach`;
  `attachment <id> <n>`; `rm --comment` and `rm --attachment`; `projects`,
  `labels`, `statuses`, `vocab`, `stats` and `me` (use `auth status`, or
  `config show` for a local board's `--as`); `auth get`; `skill list`;
  `admin create-workspace|workspaces|create-token|tokens|revoke-token`; and
  the top-level `healthcheck`. Every caller in the repo moved in the same
  change.
- **An unknown verb fails.** Cobra prints a parent command's help and exits
  0 when it gets an unknown subcommand, so a script calling a removed form
  would seem to succeed. Every noun goes through `group()` (`cmd/qt/main.go`)
  instead:
  - an unknown verb fails as an unknown command at the root does (exit 1,
    with suggestions);
  - a bare noun prints its help without resolving a board.
- **`comment` is both a verb and a noun.** Cobra matches only the first
  argument against `add`/`rm`, so `qt comment T-5 add` is a comment saying
  "add". On a branch-defaulted ticket, a comment whose text is exactly `add`
  or `rm` needs `--`: `qt comment -- add`.
- **`qt comment --body-file <file>`** (T-245) reads the text from a file, `-`
  for stdin, as `qt new` and `qt edit` do: long Markdown (a plan, an outcome
  report) no longer has to survive shell quoting. Text beside `--body-file`
  is an error. A text of exactly `-` is refused with a hint rather than
  posted: `qt comment T-5 - < plan.md` once posted a lone `-`.
- **MCP tool names are the API's** and differ from the CLI (`attach_file`
  vs `attachment add`, `describe_workspace` vs `workspace show`, `complete`
  vs `done`). The one place MCP prints CLI text, a local board's attachment
  commands, uses the new forms.

### Web sign-in: OIDC, server-side sessions, owned tokens (T-114)

Humans sign in to the web UI through an identity provider; agents keep
bearer tokens. coreos/go-oidc and x/oauth2 do the protocol: no passwords in
qt, no authorization engine (scopes stay workspace read/write/admin). Code:
`internal/api/oidc.go`, `internal/control/{session,identity}.go`.

- **Config.** `qt serve --oidc-issuer`, `--oidc-client-id`, env
  `CUTIE_OIDC_CLIENT_SECRET` (env only: argv is world-readable), optional
  `--oidc-name` for the button (a recognised name gets the provider's
  branded button, from its official assets, purely in the UI: T-127). All three or none; none changes nothing (the
  OIDC routes are 404 and `GET /v1/auth/methods` is `{}`). Nothing is
  provider-specific; GitLab is the first in use. **Discovery is lazy** (first
  sign-in, retried after a failure), so a provider that is down never stops
  qt from starting. The **redirect URL is derived from the request** (scheme
  from TLS / `X-Forwarded-Proto`, host from `Host`, as for signed URLs and
  `Secure`): no public-URL setting, and the provider's registered redirect
  URI is what pins it.
- **Flow.** `GET /v1/auth/oidc/login?next=` → provider →
  `GET /v1/auth/oidc/callback`, with state, nonce and PKCE (S256). The three
  values and `next` sit in a `cutie_oidc` cookie: HttpOnly, `Path=/v1/auth/oidc/`,
  10 minutes, single use, and **SameSite=Lax** because the return from the
  provider is a cross-site navigation. The callback checks state (constant
  time), exchanges the code with the verifier, verifies the ID token
  (signature, issuer, audience, expiry) and then its nonce. `next` must be a
  path on this site (query kept: T-115's `/device?code=` needs it; `//`,
  `/\`, absolute URLs and `/signin` become `/board`). Failures go to
  `/signin?error=not_invited|denied|failed`; the reason is in the server
  log only. These two routes are browser redirects, so they sit beside
  `/v1/openapi.json` rather than in the route table; `GET /v1/auth/methods`
  documents them.
- **SameSite on the session cookie stays Strict.** A browser at the end of a
  cross-site redirect chain doesn't send a Strict cookie on that navigation,
  so the first page after sign-in could look signed out. Rather than relax
  the cookie to Lax, the callback answers with a tiny same-site page (`meta
  refresh` plus a link, no script, `no-store`, `no-referrer`) that navigates
  on to `next`; that navigation is same-site, so the board loads signed in.
  The smoke suite pins it with a provider on `localhost` and qt on
  `127.0.0.1` (different sites).
- **Identities are explicit invites** (control table `identities`). An admin
  invites an email with a principal and scope (`/v1/identities`, Settings →
  People). The first sign-in with that email, **verified** by the provider
  (`email_verified`, `true` or `"true"`), binds (issuer, subject); after
  that only (issuer, subject) matches, so an email change at the provider
  keeps working and another account presenting the same email is refused.
  No invite → `not_invited`, nothing created. *Providers without
  `email_verified`* (T-176): Microsoft Entra ID never sends it, so
  `xms_edov: true` (the email's domain is verified by the user's home
  tenant; an optional claim the operator adds) counts too. It is narrower
  than `email_verified`: it vouches for the domain, not that the user
  controls the address, so it rests on the home tenant's admins being the
  only ones who assign email addresses, which the operator already trusts
  in choosing Entra. It is
  honoured from any issuer: the issuer is the operator's choice, and a host
  check would break sovereign clouds. Entra's `common`/`organizations`
  issuer is a `{tenantid}` template that never matches, so only a
  single-tenant issuer works, which rules out the cross-tenant email spoof.
  Rejected: an opt-in "trust the email" flag (its safety rests on the
  operator judging the provider, and on Entra it would admit guests and
  unverified domains), and `verified_primary_email` (Microsoft doesn't
  document who gets it or its shape). Email is unique across the
  server (one workspace per person); principal is unique per workspace, so
  a token's owner names one person. *A workspace picker later:* make email
  unique per workspace, and when the callback matches several identities,
  show a picker before creating the session; the session already carries
  its workspace, so nothing downstream changes. Group-claim mapping was left
  out (config syntax, a provider-specific claim name, auto-made principals).
  **The first admin is invited on the server** (T-120): `qt admin invite
  add <workspace> <email> [--principal P] [--scope S]` (principal: the
  email's local part; scope: write), `invite ls`, `invite rm <email|id>`,
  then signs in through the provider. They run the same control-DB
  functions as `/v1/identities` (`CheckInvite`, `CreateIdentity`,
  `Identities`, `RemoveMember`), but like `qt admin token add` they can't
  reach a running server's log: an invitee joins on first write or the next
  workspace load ("Joining on first write" below), and `invite rm` removes
  the credentials (invite, sessions, tokens acting as or owned by them;
  within the 30 s auth cache) without `member.removed`, leaving a member
  without credentials until an admin runs `qt member rm`. `invite add`
  reads the tenant DB read-only and refuses a former member's principal,
  as the web does; `invite rm` has no last-admin guard, since the operator
  on the server is the recovery path. Output is JSON like the other admin
  nouns.
- **Sessions** (control table `sessions`). The cookie holds `cs_<random>`;
  only its sha256 is stored, like tokens. A session records its method
  (`oidc` or `token`), its source (`identity_id` or `token_hash`),
  principal, scope, created, last seen (written at most every 5 min) and
  expiry (30 days, absolute). Authentication resolves principal and scope
  **from the source by a join**, so revoking the token, removing the
  person, or changing an invite's scope takes effect through the same
  30 s auth cache tokens use (revocations clear it: immediate on this
  node). The middleware maps bearer token or session to the same Actor,
  so routes, scopes, `sameOrigin()`, `/v1/ws` and `/v1/watch` re-auth (4401
  or the end of the stream on a revoked session) and `/mcp` (bearer only)
  are unchanged. Signing out deletes the session; admins list and end
  sessions (`/v1/sessions`, Settings → Sessions). Expired rows are pruned
  when a session is created. **A cookie from before T-114 holds a raw
  token and is refused:** those browsers sign in once more.
- **Tokens are owned by people.** `tokens` gains `owner` (the principal who
  minted it) and `name` (a label: "laptop", "claude-code"; T-115's device
  tokens use it). A token minted
  without `principal` **acts as its owner**, so attribution and
  commander's `--exclude-actor me` (workers share the human's identity)
  are unchanged. Any scope mints for itself at most its own scope, and
  lists and revokes its own up to that scope; an admin also lists every token
  (`?all=true`), revokes any, and mints service tokens for another
  principal (`ci-bot`), owned by the admin. Someone else's token is
  `not_found` to a non-admin. Tokens made on the server (`qt admin`) have no
  owner and only admins see them. **A token minted with a token** (as the
  bearer, or through a token sign-in) used to record it as `parent` and be
  revoked with it, down the chain; **T-169 replaced that**: tokens no longer
  mint tokens at all (below), and there is no lineage. **Removing a person**
  deletes their identity and sessions and revokes the tokens they own, in
  one transaction. **Since T-129** it is member
  removal (§12, "Workspace membership"): every token acting as that
  principal goes too, ownerless ones included (before, those stayed). The
  `/v1/tokens` routes stopped being admin-only on purpose
  (`TestOpenAPIScopes`); the handlers apply the rules above.
- **Design goal: tokens never create tokens (T-169, brendan; replaces
  T-165's "token lineage is a security boundary").** Only a session (an OIDC
  sign-in) or the server's admin CLI (`qt admin token add|rotate`) mints or
  rotates a token, so a leaked token can never produce another credential.
  The goal it replaces made every derived credential its parent's child, dying
  with it; that lineage kept producing edge cases and security questions (the
  T-165 rotation lineage, T-162's parent-cascade trigger, the T-168 lockout),
  and it isn't how other apps work: in GitHub, Linear and most others you
  create a token from a signed-in session, and tokens don't create tokens. A
  credential is a credential: revoking it revokes exactly it. **The one
  deliberate exception** is `qt serve --insecure-token-minting`
  (`CUTIE_INSECURE_TOKEN_MINTING=1`), off by default and logged as `INSECURE`
  at startup, for deployments (mainly without OIDC) that accept the risk:
  there a bearer token, or a browser signed in with one, mints, rotates and
  approves device sign-ins and MCP clients as before T-169. What it accepts:
  **a leaked token can mint tokens that outlive its own revocation**, until
  its owner's tokens are revoked. Such a token is owned by the minting
  token's owner (its principal when it has none, as for a `qt admin` token),
  so cleaning up after a leak means revoking everything that owner owns
  (removing them as a member does it in one step). A change that lets a token
  mint without that opt-in breaks this goal.
- **Rotation replaces a credential (T-165).** `POST /v1/tokens/{id}/rotate`
  (Settings → Agent tokens → Rotate; `qt admin token rotate <workspace> <id>`
  on the data dir) is the way to replace a token, routinely or after a leak.
  Which tokens you may rotate is as for revoke (your own up to your scope, any
  as admin); who may rotate is as for a mint (an SSO sign-in, or a token only
  under `--insecure-token-minting`; T-169), and a CI token never does. One
  control transaction mints a token with the old one's principal, owner,
  scope and name and revokes the old one. Nothing cascades, and the auth
  cache is cleared. (Until T-169 a rotation also re-pointed the old token's
  children to the new one and made the new token a child of the token the
  request came with; with lineage gone, neither applies.) The new token is returned
  once, with a new id, because ids are hash prefixes. Sessions signed in with
  the old token end as on revoke: if they moved over, a session made from a
  leaked token would outlive the rotation. Rotation writes nothing to the
  workspace log, so membership, assignments and leases are untouched. Only
  static tokens rotate.
  Device tokens (`qt auth login` replaces them), MCP clients' OAuth tokens
  (reconnect) and CI tokens (one per job) are `invalid` with a hint.
  **Why not revoke, then mint:** revoking first leaves the principal with no
  credential, and under T-162 it removes a service principal and unassigns
  its open tickets. Minting first and revoking second, in one transaction,
  keeps the principal.
- **Tests.** Go: an in-test provider (go-oidc's `oidctest` for discovery
  and keys, plus authorize and token endpoints that check the client
  secret and PKCE) drives binding, rebinding by subject, not-invited,
  unverified email, another subject with the same email, forged or replayed
  state, a wrong nonce, a cancelled sign-in, unsafe `next`, a provider that
  is down then up, and revocation of every source. Playwright: a fake
  provider in global setup (`web/e2e/oidc-issuer.ts`).

### Only sessions mint tokens (T-169)

The design goal is in the T-114 section above ("tokens never create
tokens"); this is how it is built.

- **One guard.** `api.(*Server).mintOwner` decides, for minting
  (`POST /v1/tokens`), rotating (`POST /v1/tokens/{id}/rotate`) and
  approving a device sign-in or an MCP client, and is the only place the
  opt-in is read. `control.MintOwner` reports what stands behind the
  request's credential (a bearer token, a token sign-in or an OIDC
  sign-in) and who would own what it mints, recording nothing. An OIDC
  session passes, as the person. A bearer token or a token sign-in is
  `forbidden` (the hint names an SSO sign-in, `qt admin token add` and the
  flag) unless `qt serve --insecure-token-minting`
  (`CUTIE_INSECURE_TOKEN_MINTING=1`) is on. A CI token never passes.
  Deny and revoke stay open: neither makes a credential. The device poll
  and the OAuth exchange mint for whoever approved and don't re-check: a
  grant a token sign-in approved just before the upgrade can still
  complete within its few-minute window (accepted, brendan).
- **Ownership under the opt-in.** A token minted through a token is owned
  by that token's owner, or by its principal when it has none (a `qt admin`
  token, the usual way into a non-OIDC deployment), so people see and
  revoke their own self-minted tokens, and cleaning up after a leak is
  revoking what that owner owns. A rotation keeps the old token's owner.
  "Revoke every token X owns" as one admin action is out of scope (People →
  Remove does it, with the membership).
- **The UI follows the server.** `Me.can_mint` (omitted when false, so
  agents pay nothing) on `/v1/me`, `POST /v1/session` and the snapshot
  comes from the same guard. Without it, Settings → Agent tokens hides Mint
  and Rotate (Revoke stays) and says how to get a token instead: the
  `qt admin token add <workspace> <principal>` command filled in, with a
  copy button; an SSO sign-in link when the server has one; and the
  `--insecure-token-minting` flag. The approve card on `/device` and
  `/oauth/authorize` offers the same in place of Approve (Deny stays). The
  API's refusal hints name the same three, the command first.
- **MCP OAuth needs someone able to approve:** it is offered (metadata,
  registration, the `/mcp` 401 challenge, the authorize routes) when the
  server has OIDC sign-in or the opt-in, and is `not_found` otherwise.
  Device login stays OIDC-only.
- **No lineage.** Migration 0004 drops `tokens.parent`; `revokeMinted`, the
  revoke cascade and rotation's re-parenting are gone, so revoking a token
  revokes exactly it, in both modes. Removing a person still revokes every
  token they own or that acts as them.
- **Existing data (release note).** Tokens minted with a token before the
  upgrade keep working, but **no longer die with the token that minted
  them**. An admin lists them (Settings → Agent tokens → All, or
  `qt admin token ls <workspace>`) and revokes any no longer wanted
  (`qt admin token rm`).
- **Dev tools** (`qtsim`, `qtload`, `qtchaos`, `make dev`) mint their agents'
  tokens with `qt admin token add` and run in the default mode, so dev
  matches real deployments. `qtsim` and `qtload` take `-data` (the server's
  data directory) and `-qt`, so `qtload` runs where the server's data
  directory is. In `make dev` the Vite proxy signs the UI in with the admin
  bearer, so Agent tokens shows those instructions there.
- **Tests.** `TestTokenMintingModes` runs every refusal (bearer mint and
  rotate; token sign-in mint, rotate, device and OAuth approval) with the
  flag off (`forbidden`) and on (succeeds), plus SSO in both modes, the
  ownership rules, the no-cascade revoke and `can_mint`;
  `TestUpgradeDropsTokenLineage` upgrades a version-3 system.db holding a
  parent → child pair and revokes the parent. Insecure mode has no UI smoke
  step: the suite stays one step per interaction.

### Auth cache bounds (T-209)

The 30 s auth cache (`control.cachedAuth`, shared by tokens and sessions)
used to be one map of valid and refused hashes that was replaced whole
past 100k entries. A spray of >100k distinct bogus bearers, which needs no
credential, therefore evicted every valid entry: QA measured `/v1/me` at
0.31 → 14 ms during one.

- **Two maps.** Valid credentials and refusals are cached separately, so
  unauthenticated traffic only ever fills the refusal map, and valid entries
  are never evicted by it. Repeated bad tokens still skip SQLite for up to
  30 s.
- **Bounds.** Each map holds at most 100k entries (`authCacheMax`). A full
  refusal map is dropped whole. That evicts no valid entry. What it costs is
  one more SQLite lookup for each refused token presented again, until it is
  cached again, and that load is shared with valid requests. (A spray of
  distinct tokens misses the refusal map anyway.) A full valid map evicts
  one arbitrary entry per insert. Only holders of valid credentials can grow
  it, e.g. by creating sessions.
- **Revocation during a lookup wins.** `clearCache` (every revocation) bumps
  a generation counter. A lookup that spanned a bump answers its request but
  caches nothing, so a credential read just before its revocation committed
  is not re-cached for 30 s. This costs no extra query, unlike re-reading
  the row after writing the entry.
- **Signing out an unknown session clears nothing.** `DELETE /v1/session`
  needs no credential, and used to clear the whole cache for any `cs_`
  cookie, the same flush as the spray for one request. It now clears the
  cache only when it deleted a session.
- **Tests.** `TestAuthCacheBounds` covers all four.

### Workspace membership (T-129)

Who belongs to a workspace lives in its **event log**, so the engine can
check people inside the single writer (T-128's assignee validation) and
`qt admin verify` can prove it. The control DB keeps the credentials
(invites, tokens, sessions) and follows the log. Local boards have no
control DB, so for them the log is the only place membership can live.

- **Events.** `member.added {principal}` and `member.removed {principal}`.
  They are workspace-level (no ticket id, no ticket version bump) and carry
  the principal only: email, name and scope stay in the control DB, so the
  log holds no PII and scope remains auth, not state. The engine keeps
  current and **former** members. Former members stay displayable and named
  on history, but can't be newly assigned. The projection is the `members`
  table (migration 0010), part of the snapshot that `qt admin verify`
  compares with a replay. The board snapshot carries `members` (current
  principals), and the web store follows `member.*` live.
- **Membership ends by removal, or with a service principal's last
  credential (T-162, brendan).** A person stays a member until removed:
  revoking their tokens, even their last, removes nobody. A **service
  principal** (a principal with no invite) exists only through its
  credentials. It joins when an admin mints its token, creates its CI
  policy or its token first writes, and it **leaves when a revoke takes its
  last live credential**: no unrevoked token and no CI trust policy. It is
  removed exactly as People → Remove would, with `member.removed`, its
  open tickets unassigned and its leases released. Done and cancelled
  tickets keep it.
  - **Triggers:** `DELETE /v1/tokens/{id}`, `DELETE /v1/ci/policies/{id}`,
    and a removed member's tokens, such as the service tokens an admin
    minted. (The cascade to the tokens minted with a revoked token went with
    token lineage in T-169.)
    `Service.RevokeSweep` takes `CredentialedPrincipals` (invite ∪
    unrevoked token ∪ CI policy, the same set the load-time sync adds from)
    before the revoke and again after it. Every principal that dropped out
    is removed in one commit. The writer re-reads the control DB, so a
    token minted for it meanwhile keeps it. A revoke that leaves everyone a
    credential writes nothing. Member removal runs the same sweep in its own
    commit.
  - **Never removed:** people, because an invite is a credential, and **the
    revoker**: revoking your own token only revokes it, as you can't
    remove yourself. On a token-only server (no OIDC invites), every
    principal counts as a service principal.
  - **Why automatic, not opt-in:** the first build of T-162 asked first
    (`remove_member`, a checkbox). Rotation (T-165) made that unnecessary:
    replacing a credential is `POST /v1/tokens/{id}/rotate`, which never
    leaves the principal without one. Nothing else has a reason to keep a
    credential-less service principal around. To hand its open tickets to
    someone instead, use People → Remove with "Reassign open tickets to"
    (`transfer_to`), which revokes the credentials too.
  - **The revoke dialog** in Settings → Agent tokens states the
    consequence, for an admin revoking a service principal's token when no
    other unrevoked token or CI policy acts as it: "This is <p>'s last
    credential: <p> will be removed and N open tickets unassigned. To
    reassign them instead, use People → Remove."
  - **Accepted gaps:**
    - A token that **expires** rather than being revoked removes nobody, and
      until it is revoked it still counts as a credential.
    - The offline `qt admin token rm` and `qt admin invite rm` can't write
      `member.removed`. `token rm` prints a hint naming `qt member rm <p>`
      for each principal it left with no credential.
    - An interruption between a revoke and its sweep leaves a member
      without credentials.

    In each case People → Remove finishes the job.
- **Two databases, one safe in-between state.** Every operation that
  touches both is ordered so an interruption leaves only "a member without
  credentials", which is harmless, and a retry finishes the job.
  - **Joining writes the event first, then the credential:**
    - an invite (`POST /v1/identities`);
    - an admin minting a token for another principal (`POST /v1/tokens`
      with `principal`);
    - `POST /v1/members` / `qt member add`, which makes a member with no
      credentials.

    A failed event fails the call before any row is written. Refusals the
    control write can predict (an email already invited, a token name too
    long) are checked before the event, so they add nobody. Self-mints
    (agent tokens, device login, MCP OAuth) act as their owner, who is
    already a member.
  - **Leaving removes the credentials first, then writes the event:**
    `DELETE /v1/members/{principal}` / `qt member rm` (and
    `DELETE /v1/identities/{id}`).
    1. One control transaction deletes the invite and sessions and revokes
       every token whose principal **or owner** is that principal, then
       clears the auth cache.
    2. Then `member.removed` in one commit with ordinary `ticket.updated`
       events that unassign the principal's todo/active tickets, and
       `lease.released` (reason `member_removed`) for their leases. Done
       and cancelled tickets keep their assignee.

    **Transfer (T-162).** Both routes take an optional body
    `{"transfer_to": "<member>"}` (`qt member rm <p> --to <member>`; the
    People remove dialogs' "Reassign open tickets to", default Unassigned).
    The same `ticket.updated` events then set that member instead of
    clearing the assignee, so there is no new event type and replay is
    unchanged; the result lists them as `transferred` instead of
    `unassigned`. Leases are still released: a lease is who is working
    *now*. The target must be a current member other than the one leaving
    (`me` works); anything else is `unknown_assignee`, checked before the
    credentials go and again in the writer, so a bad target removes
    nobody. So is a service principal whose last credential goes with
    theirs (its only token is one they minted): the sweep would remove it
    in the same commit and unassign what it was handed. A rolled-back run
    of the control removal (`CredentialedAfterRemoving`) finds it first,
    and the writer sweeps before it transfers.

    It's idempotent: run again, it finishes an interrupted removal. The
    response says what it unassigned and released. A principal that held
    credentials but isn't in the log yet (a `qt admin token add` token
    that never wrote) leaves the same way: `member.added` then
    `member.removed` in that commit, so its open tickets are unassigned
    and it is former.
  - **A side effect of `owner`:** removing an admin also revokes the
    service tokens they minted (e.g. `ci-bot`, owned by that admin). This
    matches T-114's person removal, kept on purpose. A service principal
    left with no credential by it leaves in the same commit, unassigned
    (T-162, above). An admin re-mints to restore it.
- **Lockout guards.** You can't remove yourself (local boards too, where
  it would lock your own `--as` name out). On a server, a removal that
  would leave no admin credential is refused: no other principal may hold
  an admin invite or an unrevoked admin token that neither acts as nor is
  owned by the one being removed. The hint names
  `qt admin token add <workspace> <name> --scope admin`, the recovery path that
  always works.
- **Principals aren't reused.** Inviting under a **former** member's
  principal is refused (`invalid`). To bring the same person back, an
  admin re-adds them first (`qt member add`), then invites. The spec asked
  to allow the same email again, but the log keeps no email and the
  control DB has no tombstone yet (that waits for T-124's migrations). An
  admin minting for a former principal is a deliberate re-add.
  Otherwise a new "alice" would inherit the old one's history.
- **Joining on first write.** `Service.gate` wraps every write
  (`Service.Write` and the attachment upload; the only other writers are
  the `system` actor's).
  - **Never a member:** `member.added` before the write's events, in the
    same commit. Authentication already proves a credential (or the local
    socket vouches), so this is an in-memory lookup with no control-DB
    query. It covers tokens made by `qt admin token add`, which writes
    `system.db` directly and can't reach a running server's log.
  - **Former member:** the write is refused (`forbidden`, with a re-add
    hint), on servers and local boards alike. A write authenticated just
    before a removal's revocation, but reaching the writer after
    `member.removed`, must not silently re-add them.
  - **Accepted gap:** a principal minted or invited by the admin CLI that never wrote
    isn't a member (so not assignable) until it writes, the workspace
    reloads, or an admin adds it.
- **Sync at load** (`tenant.Options.OnLoad` → `Service.ReconcileMembers`).
  - **Servers:** every principal with an invite or an unrevoked token that
    isn't a current member joins. This is the upgrade migration. The
    control DB is read inside the writer, so a concurrent removal
    (credentials first, then the event) can't interleave and be undone. It
    never removes anyone. A former member with an active credential can
    only exist after an explicit re-add (a removal revokes everything that
    predates it), so re-adding them is right.
  - **Local boards** from before membership (no `member.*` yet): every
    principal that ever wrote joins, once. Tickets already assigned to
    non-members are left alone.
- **Reading.**
  - `GET /v1/people` (read scope) lists members as
    `{principal, name?, email?, former?}`; `?all=true` adds former members.
    The email comes from the invite, the display name from sign-in
    (`identities.name`, T-130).
  - `describe_workspace` / `/v1/vocabulary` carry `members` (current
    principals); there is no separate MCP tool.
  - `qt member ls [--all]`.
  - The board's assignee filter lists current members plus anyone an open
    (todo/active) ticket still names or a lease holds, so a removed member
    drops out once unassigned (T-162). Filtering history by a former
    member isn't offered.
- **Moved to T-128** (done there, see People on tickets): the assignee
  integrity check in `qt admin verify` and Settings → People's
  service-principal rows and Remove action.

### People on tickets (T-128)

Reporter, assignee and `me` all key off the **principal**
(`model.Actor.Name`) in every auth mode: an admin or service token's
principal (`root`, `ci-bot`), a person's own principal for the tokens they
mint and their browser session, and `X-Cutie-As` / `--as` on a local board.
Token-only servers need no OIDC: `root` reports what it creates, is a
member (it has a token), and is assignable.

- **Reporter.** Each ticket has `reporter`, the actor of its
  `ticket.created`. No new event type and no payload field: replay reads
  the event's actor, and workspace migration 0011 backfills the column
  from the log, so `qt admin verify` checks it like any projection. It is
  read-only (clients never send it; it is an unknown field), behind
  `fields=` (`+reporter`, `all`), in the board snapshot, and filterable
  (`reporter=name|me`, `qt ls --reporter`, MCP `query_tickets`, the web
  "Reported by me" chip). It isn't checked against membership and stays
  after the reporter leaves.
  - **Why a field, against "keep the ticket small":** it is a derived,
    immutable fact every ticket has, not a custom field. Agents and the
    web UI need "what did I file" in one call, and the event log alone
    can't answer that without a scan.
- **`me`** resolves to the caller's principal wherever a person is named:
  the assignee on create, update and batch (in the writer, from the
  command's actor), the `assignee` and `reporter` query filters, and the
  existing `claim_next` filter and watch `exclude_actors`. `-` and `""`
  unassign.
  So `me` and `-` are refused as principal names (tokens, invites,
  member add, `--as`): nobody could be assigned a principal spelled
  that way. `system` is refused the same way (T-132): it is the
  server's own actor (`engine.SystemActor`: lease expiry, the load-time
  membership sync), and history must tell the server from a person or
  bot. The check is `control.ValidPrincipal`, `invalid` with a hint.
  Existing data isn't rewritten: a `system` token, invite or member
  made before this keeps working.
- **Assignee filters take a list (T-163).** The `assignee` filter on
  `query`, `claim_next`, `qt ls` and `qt claim --next` is a comma list of
  principals, `me` and `-`; a ticket matches any of them. `me,-` ("mine or
  unassigned") is what `commander auto` fills its slots from, so one
  person's commander never starts another person's ticket. The wire type
  stays a string; the compiler ORs the `byAssignee` bitmaps.
- **Assignees must be current members** (decided: an easy typo
  otherwise).
  - Checked in the writer under the `Tenant` lock against the engine's
    member set, like the dependency cycle check, so it is atomic with the
    write. It applies to create, update and batch on every surface; a
    batch fails as a whole.
  - The error is `unknown_assignee` (422, like `unknown_label`), with
    `extra.assignee`. The message names the problem (`no member named
    "brendon" in this workspace`, or `alice is no longer a member of this
    workspace`). The hint suggests the closest current member (a prefix
    either way, else edit distance within a third of the name, at least
    2), points at `GET /v1/people`, and says how to add one: `qt member
    add <name>` (POST /v1/members) on a server, where it also covers a
    token minted by the admin CLI that hasn't written yet; `qt member add`
    for a teammate who hasn't acted yet on a local board.
  - **Only a change is checked.** Unassigning always passes, and so does
    keeping the current assignee: a ticket assigned before this rule, or
    whose assignee has since left, keeps it through writes that don't
    change it. `claim_next {assignee}` is a filter, not an assignment.
    Replay never checks.
- **`qt admin verify` proves the rule.** Replaying, it fails (`INTEGRITY`)
  on any `ticket.created` / `ticket.updated` that sets a non-empty
  assignee who isn't a current member at that seq, once the workspace has
  had any `member.*` event. Earlier events are grandfathered. Deploy T-129
  and T-128 together: free-text assignees written between a membership
  release and this one would fail verify.
- **Web UI.** The assignee field is a members-only picker (display names
  from `/v1/people`, "Assign to me", "Unassigned"; no free text). Ticket
  detail shows the reporter. Display names replace principals on cards,
  list rows and the people filter, falling back to the principal. The
  people filter has "Assigned to me". Settings → People also lists members
  without an invite (service principals) with a Remove action
  (`DELETE /v1/members/{principal}`). The store keeps `board.people`
  (`/v1/people?all=true`, refetched on `member.*`) and `board.nameOf`.

### CLI device login (T-115)

`qt auth login` signs the CLI in without copying a secret, as `gh auth
login` does: qt runs its own device authorization grant (RFC 8628's shape,
provider-agnostic), and approval happens in the web UI under a T-114
session. Code: `internal/control/device.go`, `internal/api/device.go`,
`cmd/qt/device.go` (`deviceLogin`, which T-116's `qt mcp setup` reuses
through `qt auth login`), and
`web/src/routes/device`.

- **Flow.**
  1. `POST /v1/auth/device {device, client}` (public) returns
     `device_code`, `user_code` (`ABCD-EFGH`, 8 letters with no vowels),
     `verification_uri` (`/device`, derived from the request like the OIDC
     redirect), `verification_uri_complete` (`?code=` filled in),
     `interval` (5 s) and `expires_in` (10 min).
  2. The CLI prints the link and code and opens the link when the machine
     has a desktop (`--no-browser` doesn't).
  3. At `/device`, signed out goes through sign-in and back, since `next`
     keeps its query. The page shows the device (`user@host`), the client,
     the time and the address (the connection's, or behind
     `--trusted-proxy` the last `X-Forwarded-For` hop; T-213). It asks the person to check the code matches, and offers
     Approve or Deny.
  4. The CLI polls `POST /v1/auth/device/token`. The RFC's answers are
     our error codes (HTTP 400): `authorization_pending`, `slow_down` (the
     interval grows by 5 s, and `extra.interval` says the new one),
     `access_denied` and `expired_token`. On approval it returns
     `{token, info}` once. When the server doesn't answer, or answers
     5xx (a restart or deploy), the CLI backs off (up to 30 s) and keeps
     polling until the code expires.
- **Approval takes a browser session.** `POST
  /v1/auth/device/{code}/approve|deny` accepts only the session cookie, so
  the same-origin check applies, and refuses a bearer token. Approving makes
  a credential, so since T-169 it takes an SSO sign-in (a token sign-in is
  `forbidden` unless the server runs with `--insecure-token-minting`);
  denying doesn't: any signed-in member may deny a pending sign-in (T-213).
  Any scope may approve. The token's scope defaults to write (or the approver's own, if
  lower), at most their own, so the admin option appears only for admins.
  A leaked laptop token can't manage people or tokens unless admin was
  chosen on purpose.
- **Minting happens at the poll, not the approval.** Approval records the
  approving session and the scope; the next poll mints the token in one
  transaction as whoever that session is *now*. If the session ended in
  between (signed out, revoked, or its token or person removed), the poll
  is `access_denied`, so no token outlives its approver's revocation. The
  scope is capped at the session's current scope. Nothing raw is stored:
  device and user codes are kept as sha256 hashes (control table
  `device_grants`), and the token exists only in the poll's response.
- **The grants table is capped** at 100,000 rows (T-208): starting a
  sign-in is unauthenticated, so at the cap expired grants are swept and a
  new one is refused with `unavailable` (503, try again shortly) rather
  than evicting one someone may be approving.
- **The credential is an ordinary owned token** (`tokens.kind = 'device'`):
  - owner and principal are the approver (under `--insecure-token-minting`,
    a token sign-in's token is owned by that token's owner, or its
    principal when it has none, as for any token-made token; T-169);
  - it is named `<device> <client>`, e.g. `ann@laptop qt-cli`;
  - it is listed and revoked in Settings → Agent tokens, `/v1/tokens` and
    `qt admin token`; revoking it signs the CLI out.
- **Signing in again from the same device replaces its token.** A
  device token with the same owner, principal and name is revoked in the
  minting transaction, so a service principal's sign-in from a machine (a
  token sign-in under `--insecure-token-minting`, owned by its token's owner)
  never takes the owner's own token from it. Hand-made tokens with that name
  are left alone.
- **90 days idle.** A device token unused for `DeviceIdleTTL` stops
  authenticating. `last_used_at` is written on an auth-cache miss, at most
  every 5 minutes as for sessions, so the cache-hit path is unchanged.
  `TokenInfo.expires_at` shows when it will lapse, and the UI hides lapsed
  ones. Lapsing is not revocation: nothing is written, and tokens minted
  with it are unaffected. A browser session someone signed in to with a
  device token lives out its own 30 days.
- **One limit, per device code: the poll interval.** No general rate
  limiter. A user code is single-use, lasts 10 minutes, and has 20^8
  values, and looking one up needs a token or a signed-in session.
- **Without OIDC there is no device sign-in.** `POST /v1/auth/device` is
  `not_found`, and the CLI falls back:
  - in a terminal, to the masked token paste;
  - otherwise, to an error saying to pass `--token-stdin`;
  - `--device` refuses the fallback.

  `--token`/`--token-stdin` are unchanged. With no token flag, device
  login runs without a terminal too: the link goes to stderr, so an agent
  can relay it to a person.
- **Tests.**
  - Go control tests cover expiry, idle lapse, replacement and an ended
    approver.
  - API tests cover the routes, the browser-only approval, scopes, deny and
    re-login.
  - A CLI test drives `qt auth login` against a server and approves
    through the API.
  - The smoke suite runs the browser step through the fake provider:
    signed out → provider → `/device` → Approve → the poll's token is the
    SSO user's, write.

### Client address and denial on device sign-in (T-213)

Two decisions (brendan, 2026-12-13) on the approval page:

- **`X-Forwarded-For` is trusted only behind a declared proxy.** `qt
  serve --trusted-proxy` (`CUTIE_TRUSTED_PROXY=1`), default off. On,
  `clientIP` (`internal/api/device.go`) reads the last hop, the nearest
  proxy's view (earlier hops are the client's to write; behind a chain of
  proxies it is the next proxy out, unless the nearest one puts the client
  last); off, the connection's address, so a directly exposed server's page
  can't show an address the requester chose. Behind a proxy without the
  setting the page shows the proxy's address: harmless, just less useful.
  Only the client address: `X-Forwarded-Proto` (secure cookies, the OIDC
  redirect) is out of scope. The VM template (`deploy/tofu`, behind Caddy)
  sets it.
- **Any signed-in member may deny a pending sign-in, by design.** Denying
  needs the user code, which `qt auth login` gives only the requester (in
  the terminal and the `?code=` link it opens), so the code is the
  capability: whoever obtains it can deny or approve, and approving is the
  greater power, which mints a token as the *approver*, not the requester.
  A pending grant has no owner to restrict denial to. No code change.

### One-command MCP setup (T-116)

`qt mcp setup [claude|opencode|codex]...` (the command in `cmd/qt/mcpsetup.go`;
the clients in `internal/mcpsetup`) connects an
agent harness that runs a command. It registers a `cutie` server
running `qt mcp`, at a scope that follows the board `qt mcp` would find
here, and signs in first only when that is the login.

- **A local board gets the repo's entry; anything else gets the user
  entry.** The board is found the way `qt mcp` finds it (`CUTIE_DB`, then
  `CUTIE_URL`+`CUTIE_TOKEN`, then a `.cutie/db` here or in the main checkout),
  with `-e` values over the environment.
  - *Local board:* no sign-in, and Claude Code's `local` scope. A user
    entry would start in every session on the machine and fail, with no
    board, wherever there is no login. Local scope is private (no file
    in the repo), and Claude files it under the main checkout's path, so
    linked worktrees share it. Verified with Claude Code 2.1.330 from a
    subdirectory and a sibling worktree, where it connects to the main
    checkout's board. OpenCode has no private per-repo scope, so its entry
    is the project `opencode.json`. An untracked one is not read from a
    worktree (verified with `opencode debug config --standalone`), and qt
    says so unless git tracks the file.
  - *No board:* `qt auth login` (device login, client `qt-cli`, so the CLI
    and MCP share one token; it asks for the URL on a terminal, and an
    agent passes `--url`), unless `CUTIE_URL`+`CUTIE_TOKEN` or a login the
    server accepts (`/v1/me`) makes it unnecessary. Then the user entry:
    one serves every repo, including new worktrees, since `qt mcp`
    resolves the board per directory.
  - `--scope local|project|user` overrides the choice. `project` is
    `.mcp.json` / `opencode.json` at `git rev-parse --show-toplevel`, for a
    team to commit. `--as` and `-e` belong in a repo's entry (they imply
    `local`, and `user` refuses them).
- **One name everywhere.** A repo's entry uses the same name as the user
  one, since a different name would load both and duplicate every tool.
  Claude Code's precedence is local > project > user, and OpenCode's
  project config overrides the global one. Verified with Claude Code
  2.1.330 and OpenCode 2.3.2: one `cutie`, the repo's. Claude's
  `mcp list` adds a "conflicting scopes" diagnostic (aimed at OAuth
  endpoints), and qt's output says that's expected. A same-named entry
  elsewhere that wins here (Claude's local scope, a project file,
  OpenCode's `opencode.jsonc` read after `opencode.json`) is named in a
  note and left alone.
- **Writes go through each client's own CLI; qt only reads their files**
  (to show the diff and for `--dry-run`).
  - Claude Code: `claude mcp add-json --scope local|project|user cutie
    '<json>'`. The JSON is an argument because `add-json` refuses stdin
    inside a Claude Code session (2.1.330), where agents run this. The
    entry holds no token unless `-e` adds one; only putting back a
    pasted-token entry puts a token in argv, as OpenCode's `--env` does
    for `-e` values. Claude rewrites `~/.claude.json` while running, so qt
    never writes it.
    `add-json` refuses a name that exists, so a replace is `remove` then
    `add-json`. If the add fails, qt puts the saved old entry back the same
    way, and if that fails too it prints the command to re-add it, token
    masked. The user is never left without an entry.
  - OpenCode (2.x keeps servers under `mcp.servers`): `opencode mcp add
    [--global]`. It replaces a same-named entry in place and keeps the
    file's other keys, formatting and JSONC comments. At project scope
    setup also sets `experimental.mcp_skills: true` in that same file
    (T-141): OpenCode loads a server's SEP-2640 skills only with the
    flag on, and it is off in release builds. The edit (`setJSONBool`
    in `json.go`) is a textual splice that keeps everything outside the
    inserted member byte for byte, JSONC comments included, and it runs
    after the CLI's own rewrite, which therefore cannot clobber it. A
    flag already on is left unspoken; one explicitly off is the user's
    choice, left alone with a line saying the skills stay off. At user
    scope the global config is never edited (§12, T-141). Once the flag
    goes GA, writing it is redundant but harmless; a follow-up drops it.
  - Codex (T-157; 0.174): `codex mcp add cutie [--env K=V] -- qt mcp`,
    which always writes `$CODEX_HOME/config.toml` (default
    `~/.codex/config.toml`): Codex's CLI has no scope. It replaces a
    same-named entry in place and keeps the file's other tables and
    comments, but rewrites the entry's own table whole: keys added to it
    by hand (`default_tools_approval_mode`, `tools.*`) are dropped, and
    `codex mcp get` doesn't show them, so after a replace setup says to
    add them again. A repo's entry is `<repo>/.codex/config.toml`, written by
    the same CLI with `CODEX_HOME=<repo>/.codex`; Codex makes a `tmp/`
    there, which qt removes when the run made it. Like OpenCode, Codex
    has no private per-repo scope, so `local` is that project file, and
    it reaches a linked worktree only once committed. Codex reads it only
    in a trusted project (trust follows the main checkout, so its
    worktrees count), and it then wins over the user entry. Verified in
    a throwaway `CODEX_HOME` with `codex mcp list` from the main checkout
    and a worktree. qt reads the old entry with `codex mcp get cutie
    --json` (run in that `CODEX_HOME`, outside any project, so a trusted
    repo's entry never stands in for the user's), keeping the transport's
    fields minus its type and empty values, rather than parse TOML; a dry
    run does this read too. Codex starts MCP servers with only `HOME`,
    `LANG`, `LC_ALL`, `LOGNAME`, `PATH`, `PWD`, `SHELL`, `SHLVL`, `TERM`
    and `USER`, in the session's directory, so setup notes any of
    `CUTIE_URL`, `CUTIE_TOKEN`, `CUTIE_DB` or a non-default
    `XDG_CONFIG_HOME` that is set in its shell and not carried by `-e`:
    `qt mcp` would never see it.
- **Shown, then replaced.** An existing entry (e.g. a URL with a pasted
  token) is replaced without a prompt, since agents run this too. The
  change is printed as a diff with `cutie_` tokens masked. `--dry-run` signs
  nobody in and runs no client. The old entry's `/mcp` URL is the default
  server to sign in to.
- The entry runs plain `qt` when that finds this binary on `PATH`, else its
  absolute path.
- **One adapter per client, in `internal/mcpsetup`.** `mcpsetup.go` has
  the `adapter` interface, the `clients` registry and the shared flow
  (pick, plan, diff, apply); `claude.go`, `opencode.go` and `codex.go` each plan their
  target (where the entry lives, the old entry, precedence notes), write
  it through the client's CLI, and add any after-write hints; `json.go`
  reads JSON/JSONC and masks tokens. The command (flags, scope choice,
  sign-in) stays in `cmd/qt/mcpsetup.go`.
  **Adding a client:** a file in `internal/mcpsetup` implementing
  `adapter` plus one entry in `clients`, its line in the command's help
  text, and a test next to its adapter (`<client>_test.go`). Both
  packages' tests share the fake-client harness in
  `internal/mcpsetup/mcpsetuptest`; a new client's CLI goes in its fake.
  A new harness touches more than this package:
  [adding-a-harness.md](adding-a-harness.md) lists every touch point.
- Tests use fake `claude`/`opencode`/`codex` scripts that log their calls. The real
  clients were checked by hand in a sandboxed `HOME`/`XDG_*`/
  `CLAUDE_CONFIG_DIR`/`TMPDIR`. OpenCode commands such as `mcp list`
  talk to a per-user background service on a fixed port, which from a
  sandbox would be the real one: give the sandbox its own (`opencode
  service set port <free port>`), run `opencode serve --service` there,
  then `opencode mcp list` (repeat it if the first call races the boot).
  `--standalone` avoids the service but lists no MCP servers.
- **End-to-end tests (T-126).**
  - *`TestMCPSetupMatrix`* (`make test`, fake clients) runs setup over
    board combinations and edge cases. Combinations: a hosted login, a
    login plus a `qt init` board, a repo mapped to a project (also from a
    linked worktree), `CUTIE_URL`/`CUTIE_TOKEN`, and `--scope local` with no
    board. Edge cases: a dead server, setup run twice, no client on PATH,
    an unknown client. Each row then starts the entry's command from the
    client's directory, as the client would, calls `create_ticket`, and
    checks which board and project the ticket landed in.
    `TestMCPSetupDeviceLogin` covers a pasted `/board` URL (T-125).
  - *`TestRealClients`* (`make test-clients`, the CI job `test-clients`)
    drives the real clients in a sandboxed `HOME`/`XDG_*`/
    `CLAUDE_CONFIG_DIR` with an allowlisted environment, on a hosted board
    (repo mapped to OPS) and a local one. Setup runs twice: the second run
    must find the entry the real client wrote, which checks the config
    shapes qt reads. Then one fixed prompt creates a ticket with a nonce
    title, and the test asserts on the board, never the model's text,
    retrying the model step once.
  - Claude Code runs `-p` with `--tools ""`, only
    `mcp__cutie__create_ticket` allowed, `--max-turns 4`, a
    `--max-budget-usd` cap and thinking off. An `sk-ant-oat` value in
    `ANTHROPIC_API_KEY` (a `claude setup-token` token) is passed as
    `CLAUDE_CODE_OAUTH_TOKEN`.
  - Codex (T-157) runs `exec --ephemeral` in a read-only sandbox with
    `approval_policy="never"` and low effort, `CODEX_API_KEY` from the
    variable of that name. Codex asks before any MCP tool that writes, and
    `never` then fails the call ("requires approval"), so the test approves
    `create_ticket` alone: it appends
    `[mcp_servers.cutie.tools.create_ticket] approval_mode = "approve"` to
    the config file setup wrote the entry to. Not as a `-c` on the run:
    Codex checks a `-c mcp_servers.cutie...` override as an entry of its
    own before a repo's `.codex/config.toml` merges in, so on the local
    board it fails with "invalid transport" (T-267). `--trust` saves trust
    for the repo in the sandbox's `~/.codex`, so the local board's
    `.codex/config.toml` is read. The job installs Codex's standalone
    release binary and, beside it, `codex-code-mode-host`, which current
    Codex runs tool calls through (npm bundles it; T-267).
  - OpenCode runs `run` on the sandbox's own service (its HOME and its
    port are the sandbox's, so never the user's real one) with
    `OPENCODE_CONFIG_CONTENT` denying every permission but
    `cutie_*` and the board's skills (`skill` on
    `cutie:*`) and setting `experimental.mcp_skills: true` — the
    test's own config, since a user-scope setup no longer writes the
    flag (T-141) — capping the agent at 6 steps. The sandbox gets its
    own service port for setup's `opencode mcp add`. The run loads one
    board skill through the native skill tool before the create (T-141),
    and setup's output names the config it wrote, which the test checks
    carries the flag at project scope (the local board) and does not
    gain it at user scope (hosted). After a passing run,
    `opencode api` asserts that the session's messages hold the skill's
    SKILL.md body — the native skill tool resolving
    `cutie:skill` by name is what pins registration — and
    that the server's instructions are gone from the session, logged
    rather than asserted when the API shows nothing to check. The skill
    registry itself is recorded, not asserted (T-141's assert-or-log):
    the run's `OPENCODE_CONFIG_CONTENT`, which its permissions need and
    through which alone the sandbox service is reachable, also hides
    file-based MCP entries from the service's location-scoped lookups,
    so once the run's session ends no queryable location lists the
    skills (verified against faithful replicas of both boards).
  - Models come from `CUTIE_E2E_CLAUDE_MODEL` and `CUTIE_E2E_OPENCODE_MODEL`.
    OpenCode's key comes through `CUTIE_E2E_OPENCODE_KEY_VAR`, the name of the
    variable its provider reads, plus the provider key it names. The test
    passes that one variable under its own name, so the repo names no
    provider. The CI variables are unprotected so MR pipelines see them,
    and a client missing any of its variables is skipped.
  - MR runs pin the client versions. The weekly schedule (Mondays, main;
    every other job opts out of schedules) installs the latest. OpenCode 2
    comes from its GitHub release (not on npm, and `opencode.ai/install`
    installs only v1), "latest" being the newest v2+ tag.
  - On GitHub, `.github/workflows/test-clients.yml` runs it weekly and by
    hand (`workflow_dispatch`, no inputs), never on pull requests, always on
    the latest clients. Write access is enough to dispatch it, with no
    reviewer gate: its `test-clients-weekly` Environment holds the keys and
    accepts `main` only, so a dispatch from any other branch never reaches
    them. T-267 added the manual trigger, reversing T-178's schedule-only
    rule.
  - One run of all four cases cost about $0.0025 per Claude case (2 turns).

### MCP OAuth for URL-only clients (T-117)

Clients that take only a URL (claude.ai custom connectors) can't run
`qt mcp` or send a header we hand them: they follow the MCP authorization
spec (2026-07-28 at build time). qt is its own minimal authorization server
for them: one grant (authorization code + PKCE S256), public clients, no
refresh tokens, no JWTs. The access token is an ordinary owned `cutie_` token,
so `/mcp`'s bearer check is unchanged. Approval takes an OIDC sign-in, or
any browser session when the server runs with `--insecure-token-minting`;
with neither, MCP OAuth isn't offered (T-169). Code: `internal/api/oauth.go`,
`internal/control/oauth.go`, `web/src/routes/oauth/authorize`.

- **Endpoints.** The issuer is the request's origin (Host + TLS /
  `X-Forwarded-Proto`, as for OIDC); the resource is `<origin>/mcp`.
  - `/.well-known/oauth-protected-resource[/mcp]` (RFC 9728) and
    `/.well-known/oauth-authorization-server` (RFC 8414, with
    `code_challenge_methods_supported: ["S256"]`, auth method `none`, and
    RFC 9207's `authorization_response_iss_parameter_supported`).
  - `POST /v1/oauth/register` (RFC 7591), `POST /v1/oauth/token`
    (form-encoded).
  - The authorization endpoint `/oauth/authorize` is the web UI's approve
    page; its calls `GET`/`POST /v1/oauth/authorize` are in the route table.
  - `/mcp`'s 401 carries `WWW-Authenticate: Bearer resource_metadata="…"`
    (plus `error="invalid_token"` when a token was sent).

  The protocol endpoints speak OAuth's wire format (form bodies,
  `{error, error_description}`, unknown registration fields ignored as RFC
  7591 requires, against the API's strict-input rule), so they sit outside
  the route table and the OpenAPI document, like the OIDC redirects. Their
  shapes are go-sdk's `oauthex` types; the server metadata wraps
  `AuthServerMeta` to drop its always-written `jwks_uri` and add the RFC
  9207 flag. They answer CORS `*` (no cookies are involved), and exist only
  where `/mcp` and a control DB do, so never on a local board's socket.
- **Registration is open DCR; no CIMD yet.** Nothing is granted without a
  signed-in person approving, so anyone may register. Redirect URIs: 1–5,
  https or http to a loopback host, no fragment, the host in ASCII (an IDN
  in its `xn--` form: the approve page shows the host, and a Unicode
  look-alike such as `claude.аi` would pass for another); the name is
  trimmed and cut to 40 bytes, and one that isn't display text (T-212)
  registers as `MCP client`. The reply always says
  `token_endpoint_auth_method: none` and grant `authorization_code`,
  whatever was asked (RFC 7591 lets a server replace values).
  Registrations never approved within 90 days are dropped at the next
  registration, and past 10,000 unapproved ones the oldest go (T-208);
  approved ones are kept. Clients keep their client id and
  send it on every later sign-in (Claude Code does, even after an
  abandoned first try), and one whose registration is gone can't sign in
  until the person clears its saved sign-in, so pruning by the last
  approval would strand a client whose token was in use all along.
  Client ID Metadata Documents (the
  spec's SHOULD) mean fetching arbitrary URLs from the server (SSRF
  guards, caching) and are left for their own change; Claude uses CIMD only
  when it is advertised and falls back to DCR.
- **Authorize.** The page passes the request's query string verbatim to
  the API, which checks it on reading and again on approval:
  `response_type=code`, a known client, a registered redirect URI (exact;
  for a loopback one any port, RFC 8252 §7.3, which Claude Code needs),
  `code_challenge_method=S256` with a 43-character challenge, and a
  `resource`, if given, naming this `/mcp` (case-insensitive scheme and
  host, a trailing slash ignored). A bad client or redirect URI is shown on
  the page and never redirected to. Deny sends the browser back with
  `error`, `state` and `iss`; other errors are shown with a link back
  carrying them, never followed by itself: anyone can register a redirect
  URI, so following it unasked would make the page an open redirect (RFC
  9700 §4.11.2). `scope` only sets the
  default access (read if the client asked only for read, else write,
  never admin); the person picks at most their own. Signed out, the page
  goes through `/signin` and back with the query, as `/device` does. Since
  T-169 only an SSO sign-in approves, so a server without OIDC offers MCP
  OAuth (metadata, registration, the `/mcp` 401 challenge, the authorize
  routes) only with `--insecure-token-minting`, where a token sign-in
  approves; otherwise authorize is `not_found` and a client is given a
  `qt admin token add` token instead. The page shows the client's
  self-asserted name and, prominently, the redirect host (with a note for a
  loopback one), and never approves by itself. It shares its card
  (`ApproveCard.svelte`) with `/device`.
- **Approval takes a browser session** (same-origin, never a bearer),
  signed in with SSO unless the server allows insecure minting (T-169), and
  records a code: random, stored as sha256 with the client, redirect URI,
  challenge, scope, token name and approving session; it lasts 2 minutes.
- **The exchange mints the token**, as T-115's poll does, as whoever the
  approving session is then: an ended session is `invalid_grant`, and the
  scope is capped at the session's current one.
  - Owner and principal are the approver; the name is `<client> (<redirect
    host>)`, e.g. `Claude (claude.ai)`; kind `oauth`, which lapses after 90
    days unused exactly like `device` (`last_used_at`, `expires_at`).
  - Removing the person revokes it. (Until T-169 its parent was a token
    sign-in's token, so revoking that disconnected the client; with lineage
    gone, revoking the client's own token does.)
  - A code works once. Any mismatch (client, redirect URI, verifier) burns
    it, and presenting a used code revokes the token it gave (OAuth 2.1
    §4.1.3). The reply is `{access_token, token_type, scope}`, `no-store`.
- **No refresh tokens, no replacement.** Claude refreshes only on a 401 or
  before a stored expiry, so with no refresh token and no `expires_in` a
  revoked or lapsed token makes it ask the person to connect again: exactly
  "revoking disconnects". Short tokens plus rotating refresh tokens would
  need a grant table, reuse detection and a new token row every hour, for
  no gain over revocation that is already immediate. Every approval mints a
  new token; earlier ones lapse or are revoked by hand. Replacing by name
  (as device sign-ins do) would make two Claude accounts of one person
  disconnect each other, and with no refresh tokens leftovers are rare.
- **Hand-written, not `ory/fosite`.** The subset is small, and fosite
  brings its own token formats and storage interfaces for about ten
  entities, with no RFC 9728/8707 handling or registration endpoint; we'd
  still write the consent page and the token minting.
- **Device login stays OIDC-only** (T-115): the CLI can take a pasted
  token, and its approve routes already work under token sessions.
- **Tests.** Control: single use and replay revocation, expiry, mismatches
  burning the code, an ended session, a second approval, idle lapse,
  pruning. API: metadata (with `X-Forwarded-Proto`), the 401 challenge,
  registration rules, every authorize error and which ones redirect,
  loopback ports, browser-only approval, token errors, revoking the sign-in
  token, an OIDC session's admin opt-in and person removal. MCP: go-sdk's
  own spec client (`auth.AuthorizationCodeHandler`: discovery, DCR, PKCE,
  `resource`) connects, calls a tool, and after the token is revoked asks
  for approval again. The smoke suite approves a client signed out → token
  sign-in → approve → code → token (since T-169: an IdP sign-in instead of
  a token sign-in). Claude Code 2.1.330 was checked by hand
  in a sandboxed config (`claude mcp login --no-browser` in a terminal):
  it registers through DCR with a `localhost` loopback redirect, connects,
  and is disconnected by revoking its token, its parent sign-in token, or
  (on an OIDC server) the person. (Since T-169 the parent sign-in token no
  longer disconnects it.)

### Caps on unauthenticated rows, not a rate limiter (T-208)

Two unauthenticated endpoints write a `system.db` row per call:
`POST /v1/auth/device` (`device_grants`) and `POST /v1/oauth/register`
(`oauth_clients`). A pentest flood (~1,700 rps on one box) could grow the
system DB without limit. Device grants and unapproved client
registrations are now capped by row count, so an unauthenticated caller's
growth is bounded and only an attack reaches a cap. Approved clients are
not capped: approving one takes a signed-in person.

- **Device grants: 100,000 rows, refuse at the cap.** Grants live 10
  minutes, so the cap takes ~170 rps sustained to reach (10,000 would fall
  to one shell loop) and costs ~45 MB. Every row counts (pending, approved
  awaiting the poll, expired awaiting the prune), so the table itself can't
  pass it. At the cap the expired grants are swept at once (not an hour
  later as usual), so sign-in returns within 10 minutes of a flood ending;
  if it is still full, the start is `unavailable` (503) with a hint to try
  again shortly. Refusing beats evicting the oldest: eviction would push out
  a real person's grant mid-approval, failing late and confusingly.
- **Unapproved OAuth clients: 10,000, evict the oldest unapproved.** The
  90-day purge of registrations never approved stays: Claude Code keeps its
  client id after an abandoned first sign-in and sends it again on retry,
  so a shorter TTL would strand it. Approved clients are never counted or
  dropped. An unapproved client has no codes, so nothing dangles.
- Both run in one transaction (control DB writers are serialised), so the
  caps are exact. That transaction holds `system.db`'s write lock, so its
  cost at the cap is what a flood takes from every other control write.
  Device grants are indexed on `expires_at` (control migration 0006): the
  prunes and the count use it, and a refused start on a full table takes
  ~45 µs. Without it each refused start scanned the table twice (~17 ms),
  and a flood at the cap timed out 18 of 40 concurrent token writes.
  Unapproved OAuth clients are counted by a scan, ~1 ms per registration at
  the cap; they have no index.

**Not a rate limiter** (brendan, 2026-12-13): tokens and device codes are
256-bit, so guessing is infeasible; real users kept working through the
pentest's flood; per-IP limits don't stop a distributed attacker; and
per-principal limits would throttle agents, who are bursty, legitimate
heavy users. The T-209 auth-cache fix removed the one measured slowdown.
Self-hosters are told to rate-limit the public sign-in routes
(`/v1/session`, the unauthenticated `/v1/auth/` paths, `/v1/oauth/register`
and `/v1/oauth/token`) at their proxy, by exact path (operations docs,
"Rate limiting");
edge rate limiting for the hosted deployment is its own infra ticket
(T-222).

### CI federation: job OIDC tokens for short-lived qt tokens (T-133)

CI jobs authenticate with the OIDC token their CI provider gives each job
(GitLab `id_tokens:`, GitHub Actions `id-token: write`), not with a stored
`CUTIE_TOKEN` that a person minted, rotates by hand and loses when they are
removed. This is auth config, not a workflow rule: a policy says who gets
which workspace scope, never what happens when. Code:
`internal/control/ci.go`, `internal/api/ci.go`, `cmd/qt/ci.go`,
`templates/qt.yml`, `actions/setup-qt/action.yml`.

- **Trust policies** (`/v1/ci/policies`, admin; `qt ci policy`): issuer,
  audience, a `subject` glob over `sub` (`*` matches any run of characters;
  an all-`*` pattern is refused, and the namespace must be literal: see
  T-136 below), optional `claims` globs over string claims,
  scope read or write (never admin), and a `principal`. Stored in the control
  DB (`ci_policies`, migration 0003).
- **Who the job acts as:** the policy's principal, a non-person member that
  joins when the policy is created (as minting a service token does) and is
  the actor on its events, so `exclude_actors` can name it. Reserved names
  are refused (`ValidPrincipal`). Acting as the admin who created the policy
  was rejected: a pipeline isn't that person, and removing them would
  silently break CI. Removing the principal deletes its policies and revokes
  its tokens (credentials first, as for any member).
- **Exchange** (`POST /v1/auth/ci/token {jwt, workspace?}`, public): read
  `iss` unverified; refuse unless the operator allows it; load the policies
  naming it; only then discover the issuer and verify signature and expiry
  with go-oidc (audience is checked against each policy). The token matches
  when audience, subject and claims all do; the highest scope wins, then the
  oldest policy. A JWT names no workspace, so matches in several workspaces
  need `workspace` (`CUTIE_WORKSPACE`). A miss is 401 with a hint naming the
  furthest check that failed, in the token's own terms (its issuer, audience,
  subject, the claim's name), never a policy's contents.
- **Tokens:** `kind='ci'`, a fixed 15 minutes (`expires_at`; the auth cache
  never holds one past it), not refreshable, revoked with their policy
  (`tokens.policy`). They can't mint tokens or open browser sessions, either
  of which would turn a job's identity into a lasting credential. They are
  left out of token listings (one per job, unowned, gone within minutes),
  and expired rows are pruned on each exchange.
- **SSRF:** the issuer allowlist belongs to the operator:
  `https://gitlab.com` and `https://token.actions.githubusercontent.com` are
  built in, and `qt serve --ci-issuer` (env `CUTIE_CI_ISSUERS`) adds self-hosted
  ones. A workspace admin can't make the server fetch arbitrary URLs, and an
  unauthenticated caller can only cause fetches for issuers a policy already
  names. One provider is discovered per issuer, lazily, and a failure isn't
  cached. go-oidc's key set caches the JWKS and refetches on an unknown key
  id, which covers rotation.
- **CLI:** with `CUTIE_URL` set and no `CUTIE_TOKEN`, `qt` exchanges `CUTIE_ID_TOKEN`
  (GitLab), or fetches GitHub's token from `ACTIONS_ID_TOKEN_REQUEST_URL`
  with audience `CUTIE_AUDIENCE` or the server's origin. It exchanges once per
  invocation; CI isn't the agent hot path, and caching a token on disk would
  bring back a stored secret.
- **Install:** nothing published a `qt` binary (releases ship a distroless
  image with no shell), so the server serves its own at `GET /v1/cli`
  (public; `os`/`arch` must be the server's). The CLI always matches the
  server's version, and no release-asset hosting or hostnames are needed. Only
  the server's own platform is available. The GitHub Action
  (`actions/setup-qt`) and the GitLab component (`templates/qt.yml`, run
  in `.post` with `needs: []` on pushes to the default branch, T-137) live
  in this repo and download
  from `$CUTIE_URL`. This repo includes the component, inert until the
  `CUTIE_SERVER_URL` CI variable is set. The component also runs on `web`
  pipelines on the default branch (T-135), so "Run pipeline" retries
  completion; `qt done --merged` on a done ticket changes nothing.

### CI policy subjects: a literal namespace (T-136)

A policy's subject is the security boundary. On a shared issuer (gitlab.com,
GitHub Actions) anyone gets a validly signed job token, and a job sets its
token's `aud` freely, so the audience can't keep strangers out either. `*`
crosses `/` and `:`, so `project_path:*:…`, `project_path:mygroup*…` (also
`mygroup-evil/…`) and `repo:*/myrepo:*` trust other people's projects.
`CheckPolicy` calls `CheckSubject` (`internal/control/ci.go`):

- **The namespace must be literal and end at a literal `/`.** After
  `project_path:` (GitLab, and any `--ci-issuer`) or `repo:` (GitHub), the
  first `*` or `/` must be a `/`, and not the first character. Anything after
  it may be a glob, and `mygroup/*` covers subgroups.
- **Group- or org-wide trust stays allowed** (`project_path:mygroup/*:…`,
  `repo:myorg/*:…`): one board for many repos is a common setup, and it's safe,
  because only members create projects in a namespace you own and forks live in
  the forker's namespace. The danger is a wildcard namespace, not a wildcard
  project.
- **A literal pin claim stands in:** `namespace_path`, `project_path`,
  `repository_owner` or `repository`, non-empty with no `*`. Any of the four
  counts for any subject. One the issuer doesn't send matches no token, since
  an absent claim is a miss. The all-`*` refusal still comes first, pin or
  not.
- **Unknown shapes are refused,** with both shapes as the hint. There is no
  escape hatch, not even for a self-hosted issuer: typing the namespace is
  cheap, and any GitLab user can create personal projects there too.
- Policies stored before the rule aren't checked again: nobody used CI
  policies yet.

### CI setup: `qt ci setup gitlab|github` (T-135)

One command, run in the repo, wires post-merge completion. The policy is the
step people missed, and a hand-written subject glob is where the risk was
(`project_path:*` trusts every project on the issuer). Code:
`internal/cisetup` (one file per provider plus the registry, as
`internal/mcpsetup`), with the command in `cmd/qt/ci.go`. There are no server
changes: it uses the policy routes.

- **Derive, don't ask.** The remote is the one the repo identity uses
  (origin, else the only remote). The default branch comes from
  `refs/remotes/<remote>/HEAD`, else `git ls-remote --symref` (no prompts).
  The issuer comes from the host, and the audience is the board's origin
  (`serverOrigin`). A local board is an error.
- **Exact subjects.** GitLab gets
  `project_path:<path>:ref_type:branch:ref:<branch>` plus `ref_protected=true`;
  GitHub gets `repo:<owner>/<repo>:ref:refs/heads/<branch>`. The user never
  supplies a glob. An identical policy (issuer, audience, subject, claims,
  scope, principal) is reused. One with the same issuer, audience and
  subject that differs otherwise is refused, naming it.
- **Order.** Plan every file first, and refuse before anything is written.
  Then the policy: an issuer the server refuses stops here and prints the
  operator step, and a non-admin gets the `qt ci policy add` command
  printed. Then the files, then "left for you".
- **Vendored copies, not a component reference.** A GitLab component must live
  on the consuming project's instance, and no public home is published. So
  qt writes byte-for-byte copies of `templates/qt.yml` (as
  `.gitlab/ci/qt.yml`, with `include: local`) and `actions/setup-qt`
  (as `.github/actions/setup-qt`). They are embedded by tiny `go:embed`
  files beside the canonical sources (`templates/embed.go`,
  `actions/setup-qt/embed.go`), so what qt writes is the file this repo
  uses. A copy that differs is refused with a diff unless `--force`, which
  is also how an upgrade lands.
- **Never rewrite `.gitlab-ci.yml`.** Append a commented include block. If a
  block-list `include:` already exists, insert one entry under it at its
  indent, since a second `include:` key would be a duplicate key. A scalar,
  flow or map `include:` is refused, with the snippet to add by hand. A file
  that already names the copy, `templates/qt.yml` or a `…/qt@` component
  (outside a comment) is left alone, and the copy is written only if the
  file names it. A `.gitlab-ci.yml` that setup creates runs the job in
  `test`, not the component's `.post`: GitLab never starts a pipeline whose
  jobs are all in `.pre`/`.post`. No hostname goes in any file: the URL is
  the `CUTIE_SERVER_URL` CI variable, and the job is gated on it.
- **Print, never run** `glab`/`gh` (brendan's call): the variable isn't a
  secret, and provider CLIs and their auth stay out of qt.
- **Templates, without `text/template`.** Every generated text with values
  in it (the include block, the minimal `.gitlab-ci.yml`, the workflow, the
  printed commands) is a section of `internal/cisetup/templates/*.tmpl`,
  filled by a small `strings.Replacer` renderer. Placeholders are `{%key%}`,
  or `{%key|sh%}` / `{%key|yaml%}` / `{%key|ghs%}` to shell-quote,
  YAML-quote or GitHub-quote the value. The `{% %}` delimiters collide with
  neither `${{ }}`, `$[[ ]]` nor YAML's `<<`. A placeholder with no value, a
  value with no placeholder, or a malformed tag is an error, and tests render
  every template and parse each rendered file as YAML. Why not
  `text/template` (brendan's call during review): executing a template calls
  methods by name through reflection, which turns off the linker's
  dead-code elimination of methods for the whole binary. As the first
  template in qt it added 7.9 MB to the stripped binary (20.4 → 28.3 MB,
  +38%); with the renderer, T-135 adds 0.09 MB. cobra also imports `text/template`, but executes it only for a
  custom usage, help or version template, so the linker drops it.
  `TestNoTemplatePackages` (`cmd/qt`) fails if any other package in qt's
  import graph imports `text/template` or `html/template`, or if qt sets a
  cobra template.
  T-140 removed that guard: from Go 1.26 the reflect `Methods` iterators turn
  off the elimination for the whole program, so templates no longer change
  qt's size (about 29 MB stripped either way).

### Control DB migrations (T-124)

`system.db` has numbered migrations like the workspace DBs, in
`internal/control/migrations/NNNN_*.sql`, kept separate from the workspace
set. Both run on one runner, `internal/sqlmigrate`: a transaction per file,
the version in `PRAGMA user_version`, refusal of a database newer than the
binary ("upgrade qt"), and a read-only equality check that admin tools use.
Before this, `control.Open` ran a `CREATE TABLE IF NOT EXISTS` string on
every open and added missing `tokens` columns, which could not rebuild a
table, change a constraint or backfill, and had no version guard.

- `0001_init.sql` is the schema as of T-124 (OAuth tables from T-117 and
  the five later `tokens` columns inline). Its statements stay
  `IF NOT EXISTS` because it doubles as the **baseline**: a `system.db` at
  version 0 that already has `tokens` gets 0001 run over it (creating only
  what is missing), the missing `tokens` columns added, and version 1
  stamped, in one transaction. Nothing new goes through that column step.
- Later control schema changes are `0002_*.sql` onward.
- `0002_identity_name.sql` (T-130) adds `identities.name`: a person's
  display name from the ID token's standard `name` claim. Each OIDC
  sign-in trims it and caps it at 128 bytes (cut on a rune boundary), and
  writes it only when present and different from the stored one, so a
  rename at the provider shows up while an unchanged sign-in writes
  nothing; a sign-in without the claim keeps the stored name. It is shown
  on `GET /v1/identities` and `GET /v1/people` when known, and is PII:
  it stays in the control DB and never enters the event log. Token-only
  principals (`root`, `ci-bot`) have no identity row and no name; admins
  can't edit one by hand.
- `qt admin` commands check `system.db`'s version before opening and refuse
  any mismatch, as they do for workspace DBs; `admin workspace add` still
  creates a missing `system.db`. Only `qt serve` migrates.
- Deferred: merging the control DB into a workspace DB, and making
  `identities.email` unique per workspace (a table rebuild, now possible as
  a migration).

### Audit log (T-185)

Ticket and workspace changes were always audited: the event log records
every mutation with its actor. The control plane was not. `system.db` kept
only current state, so nothing answered "who minted the token that did
this", the first question in any incident on a tracker that hands write
tokens to agents. `0005_audit.sql` adds an `audit` table to `system.db`.

- **One row per control-plane change, in the same transaction.** Every
  audited control write (the actions below) appends its row inside the transaction that makes the
  change, so a change without its row can't commit. Writes that were one
  statement (minting, inviting, a sign-in, a CI policy, an OAuth approval,
  a CI token) now run in a transaction with their row. A refused change
  writes nothing. A member removal that finds nothing left to remove (a
  retry) writes nothing either.
- **Actions:**
  - `workspace.created`;
  - `token.minted`, with kind `device`, `oauth` or `ci` (absent for an
    ordinary token), the principal, scope, name and owner; a CI token adds
    its policy and the job's `sub` claim, which was only logged before; a
    device sign-in adds how many old tokens it replaced;
  - `token.rotated`, with the new id;
  - `token.revoked`, including an OAuth code replay, with reason
    `code replayed`;
  - `member.invited`;
  - `identity.linked`: the first OIDC sign-in binds an invite;
  - `member.removed`: the control half, with counts of the sessions,
    tokens, invites and CI policies it took;
  - `session.created` (a browser sign-in) and `session.revoked` (an admin
    ended one);
  - `device.approved`, with the device, client, IP and scope;
  - `oauth.approved`, with the client, scope and token name;
  - `ci_policy.added` and `ci_policy.removed`, the latter with how many CI
    tokens it revoked.
- **Not recorded:**
  - anything the workspace event log already holds (statuses, projects,
    labels, settings, webhooks, `member.added`/`member.removed` as
    membership);
  - signing out, denied device or OAuth requests, OIDC display-name
    refreshes and OAuth client registration (open, unauthenticated);
  - authentication failures: a burst counter would add a write on the
    unauthenticated failure path, which isn't free;
  - scope changes: no operation changes a scope today, since invites and
    tokens are immutable and rotate keeps the scope. One that is added
    records a row.
- **Actor = principal plus credential.** `actor` is the principal, or absent
  for the server's own tools and for an OAuth code replay (no one acts; the
  client replayed a code). `via` names the credential by its listed id,
  never its secret:
  - `token:<id>` and `session:<id>`: the same 12-hex hash prefixes that
    `/v1/tokens` and `/v1/sessions` show;
  - `qt admin`: the server's tools;
  - `ci:<policy>`;
  - `oidc`: a sign-in or an identity link;
  - `oauth:<client>`: a replayed code.
  A device or MCP client's token is minted at the poll or exchange, so its
  row names the browser session that approved it.
- **No secrets, no email.** Rows hold ids and names only: never a raw token,
  session cookie value, device or user code, OAuth code, PKCE verifier or hook
  secret. They never hold an invitee's email either; text people type (a
  token name, a device label, a CI job's `sub`) is recorded as given. The table is kept
  forever, so a removed person's email would never leave it, and the
  principal already identifies them. A test drives every action and sweeps
  every row for each of those values.
- **Append-only, kept forever.** Triggers abort any `UPDATE` or `DELETE` on
  `audit`. Admin actions are rare. The biggest source is one row per CI job,
  about 200 bytes, so 100k jobs is about 20 MB. Expired CI tokens are still
  pruned from `tokens`; their mint rows stay.
- **Reading it.** `GET /v1/audit` (admin) returns the caller's workspace,
  newest first. Filters: `actor`, `action` (repeat or comma list) and
  `since` (RFC 3339). Pages go back with `next_cursor`, and `limit` is
  1-500 (default 50). The same log is `qt audit` (`--since` also takes a
  duration such as `24h`) and Settings → Audit log. It is not an MCP tool:
  agents don't need it, and reading it is an admin's investigation.
- **In the control package.** Methods the API calls with a known actor take
  a `control.By` first (`ByCredential(principal, raw)`). `qt admin` passes
  `control.ServerAdmin`. `CreateWorkspace` and `CreateToken`, the server
  tools' entry points, audit as `qt admin` implicitly. Flows that know
  their own actor derive it: the device poll, the OAuth exchange,
  sign-ins, identity links and the CI exchange.

### Merge completes the ticket (T-102)

"Done" used to mean "merge request opened": the commander completed a ticket
at close-out, so its dependents unblocked before its code was on the default
branch, and the commander stacked them on unmerged branches as a workaround.
Now a merge completes the ticket.

- **Inbound triggers live in the team's CI, not the server.** The rejected plan
  was inbound GitLab/GitHub webhooks with a mapping of merge request events to
  statuses (`on_merged: <status>`): a "when X happens, do Y" rule stored in the
  server, which the "facts out, no rules in" non-goal excludes (T-101). The
  same outcome needs no server code: the team's post-merge CI job calls the
  API, so the rule is a line of their CI config, and the server only ever sees
  an ordinary `complete` or `advance`.
- **`qt done --merged[=rev]` / `qt advance --merged`** (default `HEAD`) take the
  ticket from the commit's subject only: the merged branch of a GitLab (`Merge
  branch 't-12-x' into 'main'`) or GitHub (`Merge pull request #3 from
  owner/t-12-x`) merge commit, matched as `qt` matches a branch name (the last
  `/` segment), else the ids inside parentheses in a squash or fast-forward
  subject (`… (T-12)`, `(T-1, T-2)`). Never the body: squash bodies mention
  other tickets ("filed T-140"). Parentheses only, so `fix UTF-8 decoding`
  names no ticket, and a malformed id (a prefix over 10 characters, number 0,
  as in branch `documentation-1`) isn't one either. Several ids: each is moved.
- **A merge never fails the pipeline over a ticket.** No ticket in the commit,
  or an id the board doesn't have (`not_found`), is a note on stderr and exit
  0; other errors (auth, a conflict) fail once every id has been tried. A rerun
  is the engine's existing no-op (moving to the current status), which is why
  `advance --merged` requires `--to`: "the next status" would move a retried
  ticket twice.
- **Explicit only.** `--merged` is never a fallback for a missing id: `qt done`
  on `main` after a pull must not complete whatever merged last. With an id
  argument it is a usage error, which also catches `--merged HEAD~1` (a
  separate word parses as an id) and points at `--merged=<rev>`.
- **Leases:** `complete` releases any lease, so a merge completes a ticket a
  worker still holds. Accepted: the merge ends the work. Usually there is none:
  the commander's close-out released its own.
- **Complete on merge, no new status.** With the commander's *Complete on
  merge* team rule on (off by default; on for this repo), close-out comments,
  releases its lease and leaves the ticket in the status of its last stage
  (review, or QA on a board with a QA status) instead of completing it, and
  the post-merge job completes it. A dependent is then ready only once its
  dependency has merged, so it always bases on the default branch. An
  awaiting-merge status (`merging`) was the first plan and was dropped at
  close-out: it needs a board change on every team that wants the behaviour.
  The cost is accepted: the ticket sits unleased in its stage's queue until
  merge, where that stage's worker could claim it; a commander restarting
  reads an unleased ticket in a stage status with a close-out comment and no
  worktree as waiting for its merge, not as a lapsed lease. With the rule off,
  close-out completes as before.
- **Auth** is the existing `CUTIE_URL` + `CUTIE_TOKEN` (a masked CI variable).
  Token-less CI auth is T-133, whose OIDC GitLab component is this repo's
  post-merge path: a project-wide `CUTIE_URL`/`CUTIE_TOKEN` would also reach the
  test jobs, so the repo runs no stored-token `ticket-done` job.

### Post-merge completion: every ticket, whatever the pipeline (T-137)

T-102's `--merged` read one commit and named one ticket per merge, and the
component's job sat in `.post` behind every other stage. Three gaps left a
merged ticket stuck in review.

- **The job waits for nothing.** `templates/qt.yml` gives the job
  `needs: []`, so it starts with the pipeline and a failed test, build or
  deploy (or the deploy's `resource_group`) never skips or holds it: the
  merge is the fact. GitLab accepts `needs: []` in `.post` (checked with
  `glab ci lint --dry-run`), so the `stage` input keeps its default. The
  rule that a pipeline of only `.pre`/`.post` jobs never starts is about
  stages, so a `.gitlab-ci.yml` that `qt ci setup` creates still runs the
  job in `test` (T-135). The GitHub workflow was already its own workflow.
- **A merge completes every ticket it brings in.** For a two-parent commit,
  `--merged` also collects the parenthesised ids in the subjects of
  `rev^1..rev^2`: the branch's own commits, never main's, even when main was
  merged into the branch. Same rule as squash subjects (parentheses,
  subject only). No guard on those ids (such as "only active tickets"): by
  convention a commit's `(T-n)` names the ticket it belongs to, a guard
  would cost a read per id, and it would skip a ticket filed and fixed on
  the branch without changing stage. Over main's last 60 merges this added
  T-98 and T-86 (both right) and `SEP-2640`, a spec number, which the board
  skips as `not_found`. Each id completes once, and stderr names its source
  (the merged branch, or a commit's hash).
- **A push completes every merge in it.** `--merged=<from>..<to>` reads each
  commit along `<to>`'s first parents, excluding `<from>`'s history from
  each merge's commits too: a pull merge on main or a fast-forwarded sync
  merge has the branch as its first parent, so `rev^1..rev^2` alone would
  read what main already had. The component runs it with
  `$CI_COMMIT_BEFORE_SHA..$CI_COMMIT_SHA`, the workflow with
  `github.event.before..$GITHUB_SHA`. An empty or all-zero `<from>` (first
  push, manual or web run) reads `<to>` alone. That fallback is in `qt`
  rather than the job script, so GitLab, GitHub and by-hand runs share it
  and a test covers it.
- **History.** The job clones in full (`GIT_DEPTH: "0"`, `fetch-depth: 0`),
  because a shallow boundary can drop the commits a merge brings in or let
  main's commits through. A range whose `<from>` the clone lacks is an
  error. In a shallow clone (an older hand-written config), a merge falls
  back to its subject alone, so existing setups keep working: with a note
  when its parents are in the clone, silently at depth 1, where the commit
  shows no parents.
- **Not covered:** merges a pipeline never ran for (`[skip ci]`, a cancelled
  pipeline). Retrying the pipeline completes the tip, and
  `qt done --merged=<range>` by hand covers the rest.

### Outbound webhooks (T-101)

A hook is **a watcher with a durable cursor**. The event log is already a
durable, ordered outbox: every commit has a `seq` and is never pruned, and
`watch.Hub` serves filtered reads from any cursor (ring plus store
backfill). A deliverer reads from its hook's cursor (`Since`, then `Wait`),
POSTs the events its filter matches in one request, and advances the cursor
past everything it read once the receiver answers 2xx. There is no outbox
table, no producer and no job queue (T-104 was cancelled for this reason).

**Facts out, no rules in.** This is the test for every integration: the
server may emit facts and accept API calls; it never stores "when X
happens, do Y" (see Non-goals). A hook's configuration is a filter plus
delivery settings: never conditions, transforms or actions.

**Storage: the workspace DB** (migration `0012_hooks.sql`). Hooks are
workspace state and go with its backups. Three tables:

- `hooks` is the projection of `hook.created` / `hook.updated` /
  `hook.deleted`. Its fields are `dest` (the URL's origin), `url_sha256`,
  `filter` (the watch filter, canonical), `enabled` and the creator.
  History shows who pointed the board's data at which system. Rotating the
  secret is a `hook.updated` with `secret_rotated: true` and nothing secret
  in it.
- `hook_secrets` holds the full URL and the signing secret. The URL is not
  in events because webhook URLs often carry a credential (Slack, Discord),
  and every reader sees the log (watch, history, replicas). `qt admin
  verify` checks that each hook has a row whose URL matches `url_sha256`.
- `hook_status` holds the cursor, the timestamp of its event, and the
  failing state with the last error.

Neither side table is a projection of events. Like `idempotency`, verify
never compares them, and replay leaves them alone. Hook events have no
ticket id (`Event.ID` is empty), so `ids` and `project` filters never match
them.

**The cursor goes through the Tenant as a non-event write.**
`Tx.SetHookStatus` journals the change like any other. `Batch.HookStatus`
upserts the row inside the same group commit, and a status-only batch
commits like an idempotency-only one: no event, `last_seq` unchanged,
nothing published.
- Each deliverer writes at most about once a second, plus a flush when it
  stops (eviction, shutdown, a config change). Cost on the commit path is
  one small upsert per hook per second, or one tiny transaction when the
  writer is idle.
- Delivery is at least once. The in-memory cursor moves only after a 2xx,
  so a crash re-sends at most the last ~1 s of batches; a clean shutdown
  flushes, so it re-sends at most the in-flight batch. Receivers dedupe on
  `seq`.

**Restores.** The cursor lives beside the log, so a restore rewinds both
together. The stored cursor stays consistent with the restored log, and the
watch-style check (`since_ts` against the log) passes, even though the
receiver has already seen the seqs the restored log will reuse. A receiver
deduping on seq would drop the new events silently.
- So each workspace with hooks has a sidecar file, `<db>.hooks`
  (`tenants/<id>.db.hooks`, `.cutie/db.hooks`). It records each hook's
  high-water mark, `{seq, ts}` of the last persisted cursor, and is written
  atomically after every cursor flush.
- On every hub open, the deliverer runs `watch.CheckCursor` (the check watch
  uses, moved out of `api`) against the mark. A mark ahead of the log, or a
  differing timestamp at that seq, marks the hook **failing with
  `cursor_reset`**. This catches restores and commits lost under
  `--sync normal`.
- Failing rather than sending a reset marker: a marker only helps receivers
  that implement it, and one that ignores it drops the reused seqs, which
  is the very loss this prevents. Failing is loud and needs a decision, like
  watch's 410. The admin resets to the head (the skipped range is reported)
  or re-enables, which re-baselines the mark and delivers from the restored
  cursor.
- Restore guidance: replace the `.db` with a `qt admin backup` copy and keep
  the current `.hooks`. A restore of the whole data directory (a filesystem
  or volume snapshot) also brings back the old `.hooks`, so the rewind goes
  undetected. Deleting the sidecar skips the check once.
- The sidecar doubles as the startup index. `qt serve` opens only the
  workspaces that have one (`hooks.Pending`), so backlogs from before a
  restart drain without scanning every workspace.

**Deliverers** (`internal/hooks.Manager`): one goroutine per enabled hook
of each open workspace, started from the registry's `OnLoad`.
- Ordering is per hook (one request in flight, in cursor order); hooks are
  independent of each other.
- A deliverer holds `hub.Watching(+1)` from the moment it has events to send
  until it is caught up and flushed. So a lagging or retrying hook keeps its
  workspace loaded, and eviction never drops an unsaved cursor.
- A caught-up deliverer waits without holding. If the workspace is evicted,
  `Wait` returns `ErrClosed` and the deliverer exits; the next load restarts
  it. Nothing commits while a workspace is unloaded, so a caught-up hook has
  nothing to do then.
- Admin writes run through `Manager.Reconfigure`. It stops the hook's
  deliverer (so its last flush lands before the change, never after it),
  applies the write, and starts the deliverer again.
- Local boards run deliverers in their `qt serve --db` daemon. Hooks need no
  control DB, and the daemon's idle exit waits while a hook holds the hub.

**Wire:**
- Body `{"events":[…],"cursor":N}`, with events serialised as watch
  serialises them. Up to 100 events per request.
- `X-Cutie-Timestamp` (unix seconds) and
  `X-Cutie-Signature: sha256=hex(HMAC-SHA256(secret, ts + "." + body))`. The
  timestamp is inside the MAC so receivers can trust it to reject replays.
  `X-Cutie-Hook` names the hook.
- Any 2xx is success. Redirects are not followed, the timeout is 10 s, and
  at most 64 KiB of a response is read.
- Failures retry with jittered exponential backoff from 1 s to 2 min, from
  the same cursor. After 15 min of continuous failure (and at least 3
  attempts) the hook is `failing` and pauses. `GET /v1/hooks` shows `lag`
  (head minus cursor) and `last_error`, plus a running deliverer's live
  retry error.

**SSRF.** Hook routes are admin-only. Even so, URLs that resolve to
loopback, private, link-local, CGNAT, unspecified or multicast addresses are
refused at create time and again at dial time (`net.Dialer.Control` on the
resolved address, so DNS rebinding can't get past it, and with no proxy).
`qt serve --hooks-allow-private` / `CUTIE_HOOKS_ALLOW_PRIVATE=1` lifts this for
LAN receivers. Local boards allow private addresses: they run on the user's
own machine.

**Admin API** (admin scope): `GET/POST /v1/hooks`, `PATCH`/`DELETE
/v1/hooks/{id}`, `POST /v1/hooks/{id}/reset`, `POST /v1/hooks/{id}/secret`.
The secret is shown only on create and rotate. A create's idempotency
record holds it for the replay window (24 h), in the same DB as
`hook_secrets`. No CLI or MCP tool yet. The web UI has had a Webhooks section
since T-166 (admin, desktop and phone).

### Mobile views (T-166)

Every page works at phone width (375 px) with no sideways page scroll and
touch for every main interaction. The design is the "cutie on mobile"
canvas, agreed on the ticket (decisions 894, 910, 921 and 923).

- **The phone is a separate layout, and desktop is untouched.** Below
  Tailwind's `md` breakpoint (`(max-width: 767px)`, where the Rail already
  hid), `phone.current` (`lib/phone.svelte.ts`, Svelte's `MediaQuery`)
  switches pages to phone components (`lib/components/mobile/`) or to a
  phone branch of a shared component. At `md` and up the desktop markup
  renders as before; a DOM diff of every desktop page against `main` on the
  same data showed only the new Settings sections and phone-only
  `max-md:` classes.
- **Same store, same API.** Phone views read the board store's existing
  deriveds (`columns`, `totals`, `listRows`, `plan`) and call the same
  backend methods. No route or wire type changed.
- **Shell.** A top bar (the workspace, which switches project; live state;
  search; Create) and a bottom bar (Board, List, Graph, Settings). Settings
  ends with an Account group (theme, sign out), which only the Rail had.
- **Board.** One status at a time: tabs on top, swipe for the next.
  - It opens on the status last viewed in this browser, stored per
    workspace by status id (`cutie.phoneStatus:<workspace>`). A missing or
    deleted status falls back to the first active one.
  - Filters live in a sheet and edit the same store filters as the
    FilterBar. Active filters show as removable chips.
  - **"Move to…" replaces drag**: long-press a card or row, or use the
    button in the ticket sheet. It calls `board.moveTo`, so like drag it
    changes status only, never priority.
- **List.** Grouped by status in one fixed-height `VirtualList`.
- **Ticket.** A bottom sheet at half height that pulls up to full. Expand
  opens `/tickets/<id>` as a page: the existing full-view route, so Back
  returns. `TicketDetail` gains a phone layout from its own snippets, with
  the comment box and "Move to…" pinned at the bottom.
- **Graph.** No canvas and no layout worker. One epic at a time (picker;
  `cutie.phoneEpic:<workspace>`), its open tickets in `get_plan`'s waves
  (`board.plan`), each saying what it runs after. "Longest chain" is a DP
  in wave order (`lib/graph/waves.ts`). Tapping a ticket shows its chain
  two levels each way.
- **Settings.** An index; each section is its own screen keyed by the URL
  hash (`/settings#tokens`). Rows open sheets.
  - Agent tokens step through one sheet: details, Rotate or Revoke, the new
    secret. The secret's sheet can't be dismissed, and Done before Copy
    asks first.
  - Removing a CI rule says whether its principal stays: since T-162 a
    principal left with no credential is removed.
- **Sign-in, /device, /oauth/authorize.** No card on a phone, and actions
  sit at the bottom. T-147 (a long `--oidc-name` overflowing the SSO
  button) is fixed at every width: the label wraps.
- **Frame times.** Measured on the board: 20k tickets, six agents and a
  triage bot at 20×, 10 s of rAF deltas, production build, Chromium.

  | Profile | Branch | `main` |
  |---|---|---|
  | Phone, 375 px, 4× CPU throttle, live | 54.4 fps, p95 33 ms, 9% of frames over 16.7 ms | (no phone view) |
  | Phone, 4× throttle, scrolling | 52.4 fps, 13% over | |
  | Desktop, 1440 px, live | 59.8 fps, 0.3% over | 60.0 fps, 0% |
  | Desktop, scrolling | 59.9 fps, 0.2% over | 60.1 fps, 0% |
  | Desktop, 4× throttle, live | 46.7 fps, 22% over | 46.4 fps, 22% over |

  The phone view is cheaper than the desktop layout at the same throttle.
  Its remaining long frames are the store's per-batch rebuild over 20k
  tickets (`columns`, `totals`), which both layouts share.

### Board themes (T-180)

The board's default theme matches the site and docs: Chivo, black on white,
a lime accent, heavy edges, hard offset shadows, square corners, in light
and dark. The original dispatch palette stays as **Classic**.

- **A theme is a set of token values.** Components colour themselves only
  through the tokens in `web/src/app.css` (`--ink`, `--signal`,
  `--hairline`, ...).
  - `:root` and `.dark` hold the default theme;
    `:root[data-theme='classic']` (plus `.dark`) holds Classic.
  - Only `classic` is matched, so a missing or unknown value is the
    default.
  - Shape tokens: `--edge` (card and overlay border width), `--lift` (the
    card's hard shadow; Classic's is a transparent shadow, never `none`,
    because it joins shadow lists), `--app-font` and `--app-mono`.
- **Lime is a fill, not text, on white.** It fails contrast there, so in
  light mode `--signal` is ink and lime is `--signal-wash` (selection, the
  agent-touch flash) and the primary button. On black, lime is the signal.
  - The graph's "waits on" trace needs a colour apart from ink: `--trace`
    is a dark lime in light mode.
- **Shape without per-component edits.** One unlayered block, scoped to
  `:root:not([data-theme='classic'])`, squares every corner except
  `rounded-full` (dots, avatars, bars) and gives shadcn overlays a hard edge
  and shadow through their `data-slot`. Pills and one-off accents use the
  `brut:` variant.
- **The choice is per browser**, like light/dark, and nothing reaches the
  API. mode-watcher's `setTheme` stores it (`mode-watcher-theme`). It is
  picked from the rail's theme menu, the phone's Settings → Account, or the
  command palette.
- **No flash on load.** The app is client-only, so mode-watcher's own head
  script only runs once the app boots, and dark mode used to paint light
  first. A few lines in `web/static/theme.js`, loaded by a blocking
  `<script src>` in `app.html`'s head, apply the stored theme and mode
  before first paint, using mode-watcher's keys and rules. The file was
  inline in `app.html` until the CSP (T-214).
- **Frame times.** Measured on the board: 20k tickets, six agents and a
  triage bot at 20×, production build, 10 s of rAF deltas, 4× CPU
  throttle. Default theme: 111 fps, 8–9% of frames over 17.5 ms. Classic:
  91 fps, 12.6% over. The hard shadows and 2 px edges cost nothing
  measurable.

### Label value colours (T-192)

Each `key:value` label value has a static colour, so a view can colour
tickets by a key (the Agent View, T-187, colours blocks by `area:*`).

- **The index is creation order within the key.** The n-th value created
  under a key gets `--label-(n mod 12)`. The first 12 values of any key
  never collide, and nothing is stored: label ids are assigned in creation
  order, never change, and replay reproduces them.
  - Rejected: hashing the name, even seeded by workspace. 8 values over 12
    colours almost surely collide. A seed from the project name breaks on a
    rename.
- **The snapshot's `labels` order is the contract.** It was already id
  order; `Board.Labels` now says so in the API spec, and
  `TestLabelCreationOrder` pins it live, after a reload and after a replay.
  No new wire field.
  - The UI keeps that order for labels new to the page: `HttpBackend`
    interns a payload's names in its order (id order) before sorting them
    by name for chips.
  - `$lib/labelColors` counts per key down `board.labels`, and
    `board.labelColor(name)` returns `var(--label-N)`. A label without a key
    has no colour, and consumers fall back to `--label-none` (`LabelBlock` does).
- **The palette is tuned for pixel blocks, not swatches.** The Agent View
  draws a ticket as a 12–14 px block with a black edge: the fill is the area
  value and a pattern is the kind (bug: a black centre; docs: a white
  centre; chore: a translucent white checker; perf: a lit top half). Blocks
  also sit on a black belt in light mode. So every fill has to keep all five
  patterns legible, which rules out deep and pale fills.
  `LabelBlock.svelte` is the shared primitive. It only draws: it takes a
  fill colour and a pattern (`solid`, `black-centre`, `white-centre`,
  `checker`, `lit-top`), never labels. `board.ticketBlock(t)` derives
  both from a ticket's labels: the first `area:` value by name gives the
  fill, and `kindPattern` maps the first `kind:` (bug, docs, chore, perf;
  anything else is solid). The encoding lives in that one helper, not in
  the component.
  - Every fill is at least 3:1 against black and against white (the two
    centres), and against every ground and surface in all four
    theme/mode combinations. That puts relative luminance between about
    0.11 and 0.29.
  - The translucent white (50%) is at least 1.5:1 against the fill, so the
    chore checker and perf half both read.
  - Each fill sits at least 0.12 in OKLab from each theme's `--prio-0..2`,
    `--destructive` and `--expiring`, so a label never reads as urgent. A
    mid-lightness red can't clear the priority reds, so the red slot is a
    berry (hue 350).
  - Fills sit at least 0.08 apart in OKLab, and neighbours (n, n+1 mod 12) at
    least 0.15 apart and in different lightness tiers. In that band,
    12 colours top out near 0.084, found by search.
  - The order is sky, moss, lilac, ochre, indigo, green, brown, cyan,
    magenta, blue, teal, berry, plus `--label-none` (#7f7f7f) for no
    value. There is one light and one dark set, shared by both themes.
  - Storybook's *Components/Label palette* shows every colour's five blocks
    at the real size on the ground, the surface and the belt, then zoomed,
    with the ratios read from the computed tokens.
- Label chips stay uncoloured for now; the Agent View is the first consumer.

### Skills served over MCP (T-139)

The agent skills are served by `/mcp` (and so by `qt mcp`) over the MCP Skills
extension (`io.modelcontextprotocol/skills`, SEP-2640, Beta v0.1.0). This
supersedes the installer: `get_skills`, the `install-skills` prompt, `qt
skill`, `GET /v1/skills`, the `qt_skill_*` stamps, the upgrade and merge flow
(T-85, T-88 and the stamp entries above), and `internal/skills`.

- **The trade-off, accepted.** Only hosts with MCP skills load them: Claude
  Code 2.1.332+ interactive (terminal, JetBrains, the Desktop Code tab),
  claude.ai and VS Code Copilot Agent Host. OpenCode, `claude -p`, the Agent
  SDK, cloud sessions, Bedrock, Vertex, a custom base URL, Cursor, Codex and
  Gemini get none until they ship support, and that includes OpenCode workers
  under commander. There is no tool-based fallback. (Since T-141, OpenCode
  loads them when `experimental.mcp_skills` is on; see *OpenCode opts into
  MCP skills (T-141)*. Since T-157, Codex 0.174 reads one when asked for
  it as a `skill://` MCP resource, though it lists none; commander briefs
  Codex workers that way.)
- **Wire.** One skill per `skills/<name>/` with a `SKILL.md`, at
  `skill://<name>/SKILL.md`. Every file in the directory is a resource
  `skill://<name>/<path>`, served from the embedded bytes. Its manifest digest
  is sha256 of exactly those bytes, so two builds of a commit serve identical
  digests, and a host re-asks approval only when a file changed. `cacheScope`
  is public, since the skills are the same for every workspace.
  `TestSkillCatalog` holds the catalog to Claude Code's limits (100 skills,
  100 KB per text file, 400 KB per skill). Capabilities are explicit: tools,
  resources and the extension, with no prompts and no `listChanged`.
- **Protocol 2026-07-28, so `/mcp` is stateless.** Claude Code loads skills
  only from servers on 2026-07-28 or later, and go-sdk serves that revision
  over streamable HTTP only with `Stateless: true`. Every request is
  authenticated on its own, so the session-to-token binding is gone: a client
  that switches tokens acts as the new one. `X-Cutie-Project` is read on every
  request, which clients already send. Older clients still negotiate
  ≤2025-11-25 through `initialize`, served per request.
- **Built servers are cached.** A stateless handler builds a server per
  request, and go-sdk's `AddTool` re-marshals each tool's schema to validate
  `x-mcp-header`. That cost 2.26 ms per call (`BenchmarkMCPCall`). The handler
  therefore caches servers keyed by everything one depends on: the actor, the
  default project, the base URL and the rendered vocabulary. A cached server is
  exactly the one the request would build, and a vocabulary change is a new
  key. At most 256 entries, and never cached when the vocabulary read fails.
  Result: 212 µs per call, against 209 µs before the change.
- **`qt mcp` on 2026-07-28.** A current client opens with `server/discover`
  and sends `_meta` on each request, with no `initialize`. The bridge copies
  each such message's version, method and name into `Mcp-Protocol-Version`,
  `Mcp-Method` and `Mcp-Name` (SEP-2243, base64 where needed). Without them the
  server rejects the request, and the client silently falls back to
  2025-11-25, which loses the skills. The session and reinit path stays for
  older, stateful servers or daemons.
- **go-sdk pin.** A pseudo-version of go-sdk `main` at `13d3c71`
  (`v1.9.0-pre.1.0.20261127161310-13d3c71f7f58`), because no tag contains
  `extensions/skills` (`48c1dd0`) yet. Move to the first release that does. It
  requires Go 1.26 (go.mod, CI, Dockerfile).
- **Names.** A host prefixes served skills with its name for the server
  (Claude Code: `cutie:review-loop`), so the skill text names
  siblings by bare name, "from the cutie MCP server". Worker briefs
  name a stage skill in words, not as a typed `/server:skill` command, which
  fails as unknown until a freshly started session has listed the server's
  skills. The skills dropped their `qt-` prefix (`qt-qa` became `qa`): the
  host's server prefix already says whose they are, so `quick-ticket:qt-qa`
  said it twice.
- **Team settings live in the repo, not the skills.** `CUTIE.md` at the
  repo root, beside AGENTS.md, meant to be committed. Its *Team rules* table
  overrides commander's rows by name, and its *Labels* section adds to the
  `skill` skill's, winning where they differ. Editing it never changes a
  served digest. The `setup` skill, not an MCP prompt, is the one entry
  point, because every MCP-skills host reaches a skill. It drafts the file
  with the old install prompt's tailoring.
  - **Precedence**, highest first: `CUTIE.local.md` (personal, gitignored,
    same shape; rows override by name, labels add and win), `CUTIE.md`, team
    rules and label conventions in AGENTS.md / CLAUDE.md, the skill defaults.
    The instruction file counts so guidance written there isn't ignored for
    being outside a table.
  - **Where:** at the root of the checkout the agent runs in. A committed
    `CUTIE.md` is in every worktree, so commander passes no settings path to
    workers. A worktree sees `CUTIE.local.md` only if the team's worktree
    setup command copies it in, as with any untracked config; this repo's
    `setup-worktree.sh` does.
  - At the root, not in one agent's own directory, because the skills serve
    every harness alike. `setup` adds `CUTIE.local.md` to `.gitignore` when
    it creates one.
- **Scripts.** A served skill has no files on disk, but commander runs
  `watch.sh` and the backend watchers. `setup` reads them over
  `resources/read` and writes them, verbatim, to
  `${XDG_DATA_HOME:-~/.local/share}/cutie/commander/`. It verifies
  them against `skills/commander/scripts.sha256`, which is served beside
  them and kept exact by `TestScriptsManifest`. The copy is per user, not per
  repo, because the scripts are machine tooling tied to the server's version:
  one copy serves every repo and worktree, and nothing gets committed and goes
  stale for a teammate. Commander checks the copy once per session
  (`sha256sum -c` on the manifest). When it is missing or stale, commander
  runs setup's §2 itself, says so in one line, and stops only if the
  re-verify fails (T-174), so a server upgrade needs no human step. §2
  writes each file to a temp name and renames it into place: bash reads a
  script as it runs, and the rename leaves a `watch.sh` another session is
  running on the old file. Rejected for T-174: content-addressed script
  directories (the rename already prevents the overwrite, without old
  versions to clean up) and a `qt commander` subcommand (the local `qt` can
  differ in version from the server, and orchestration code would land in
  the binary for a rare event). The scripts are product code, not settings:
  a local edit reads as stale and is overwritten. No `qt` command was added
  for this, so the CLI has no installer left.
- **Known gaps.** A 2026-07-28 `notifications/cancelled` relayed by `qt mcp`
  reaches a stateless server with nothing to cancel, so the call runs to its
  end (`wait_for_changes`: at most 60 s). An SSE `subscriptions/listen` would
  be buffered by the bridge, but nothing invites one, since there is no
  `listChanged`.

### OpenCode opts into MCP skills (T-141)

`qt mcp setup` also writes `experimental.mcp_skills: true` beside the
OpenCode entry, in the repo's `opencode.json(c)` — project scope only.
OpenCode loads a server's SEP-2640 skills only with that flag, and it is
off in release builds, so without the opt-in an OpenCode user gets the
board's tools but not its skills. Revised 2026-11-29 (brendan): the write
started at every scope; a user's global config is never edited now.

- **Project scope only; a user's global config is never edited.** Consent
  belongs to the user: a user-scope setup writes the entry and nothing
  else — no flag write, no flag read, no output line. The pre-GA window
  (a user-scope setup loads the board's tools but not its skills) is a
  README item, not a behavior: users set `experimental.mcp_skills`
  themselves until the flag goes GA.
- **Splice, not rewrite.** The edit (`setJSONBool` in
  `internal/mcpsetup/json.go`) inserts the one member textually: the
  file's formatting, JSONC comments and other `experimental` keys stay
  byte for byte. It runs after `opencode mcp add`'s own rewrite, which
  therefore cannot clobber it. Already `true` is silent; an explicit
  `false` is the user's choice, left alone with one line saying the
  skills stay off.
- **The flag replaces the instructions.** With it on, OpenCode drops the
  server's `<mcp_instructions>` block from the system prompt, so the
  `skill` skill (not a new mechanism) carries what the instructions
  taught; Claude Code is unaffected, it keeps both.
- **The test sandbox sets the flag itself.** `TestRealClients`' OpenCode
  run needs the flag on for its skills assertions, and a user-scope setup
  no longer writes it, so the sandbox's `OPENCODE_CONFIG_CONTENT` sets
  `experimental.mcp_skills: true`: the hosted subtest asserts the sandbox
  HOME config does not gain the flag, the local one (project scope) that
  the repo's `opencode.json` carries it.
- **GA drops it.** Once the flag defaults on in releases, writing it is
  redundant but harmless; a follow-up removes it.

### `qt sync` removed (T-138)

`qt sync` ran a local replica of a hosted board (`internal/replica`) so CLI
reads (`get`, `ls`, `plan`, `attachment ls`) skipped the network. It was
removed: MCP never read from it; writes, search and `me` filters always went
to the server; its one-minute freshness check meant it didn't help offline;
and it saved one round trip per CLI read, which §7.4 already answers by
putting the server next to the agents. It was also a second implementation
of the read API that had to keep matching the server (T-129 patched its
`/v1/vocabulary`). Don't re-add it.

It doesn't block HA: a standby needs synchronous replication in the
`Tenant` commit path, fencing and store-level replication, none of which
grows from this code. What HA would reuse stays: `engine.Replayer`, the
change feed's `since`/`since_ts`/`cursor_reset` semantics and the event log.
`/v1/snapshot` stays because the web UI boots from it. qtchaos now follows
the change feed with its own in-memory follower (stopped and restarted at
random during chaos, compared with the server at the end, and used by
`-scenario restore` and `-scenario evict`).

### Export (T-183)

`GET /v1/export` (read scope; `qt export`) streams every ticket that matches
`project` (a prefix; omit it or pass `*` for all) and `status` in one
response, oldest first, with no paging. There are two formats:

- **JSON lines** (`application/x-ndjson`, the default) are lossless and are
  the format an importer reads. Each line is an `engine.View` with
  `engine.ExportFields`: every stored field, plus `category` so that an import
  can map statuses by category, plus comments and attachment metadata.
  Computed and in-flight fields (ready, blocked_by, unblocks, children, lease,
  version) are left out. There is no separate export type, so a line has the
  shape of a ticket read and follows the terse rules (no nulls or empty
  values). References are ticket ids and can point forward. The spec
  documents the line as `x-item-schema` (route field `Lines`), the same way
  SSE documents its events with `x-event-schema`.
- **CSV** (`format=csv`) is for spreadsheets: one row per ticket in fixed
  columns, with no comments or attachments. Labels and depends_on are joined
  with commas, and links are `type=target` separated by spaces. A cell that
  starts with `= + - @`, a tab or a CR is prefixed with `'` (CSV injection),
  so CSV is not lossless; JSON lines are.

Shape of the read: `State.Export` renders the views under one `Tenant.Read`,
the same cost as `Board()`. The lock is released before anything is written,
so a slow client never holds up the writer. Comments are not in memory, so
`store.EachComment` reads them from a reader connection in `(n, id)` order
(the `comments_n` index), up to the ticket read's `seq`, and the handler
merge-joins them into the views as it writes. It reads 128 at a time (at
most 8 MiB, as a comment can be 64 KiB) and
calls back only between reads: a read snapshot held while a stalled client
drains the stream would make the idle-time `TRUNCATE` checkpoint, which
holds the WAL write lock while it waits for readers, stall every write for
the 5 s busy timeout. A comment can be up to one group commit behind the
ticket read (reads run ahead of durability), never ahead of it, which is
fine for an export. The scan reads the live table, so a comment (or a
ticket's comments) deleted while the export runs may be missing from it;
the export is not an as-of snapshot of comments, and backups are the
lossless copy. Errors found before the first byte are the
usual JSON error. An error after the first byte aborts the response
(`http.ErrAbortHandler`), so a client sees a broken stream instead of a short
file that looks complete. The response is gzipped when the client accepts it.

There is no MCP tool: agents don't need a whole-board dump, and it would cost
them tokens. `query_tickets` and `get_ticket` cover what agents read.
Attachment bytes stay out (they are in the backups).

### Import (T-238)

`qt import` brings one project into a project of this workspace through the
public API: `GET /v1/vocabulary`, `GET /v1/export?project=P` (the
destination's tickets, to resume) and `POST /v1/batch`. There's no import
endpoint. `internal/importer` is the core and the sources plug into it: a
converter (cutie's JSON lines now; CSV, GitHub, Jira and Linear in T-239 to
T-242) produces `Record`s, and `importer.Run` does the rest.

- **Numbers are kept.** `create` takes an optional `num`, admin scope only.
  It must be at least the project's next number, and the next becomes
  `num+1`, so a number is never issued twice or reused after a delete, with no
  other check. Replay already takes the number from `ticket.created`'s id and
  advances the next past it (`replay.go`), so there is no new event and no
  migration. `num` is capped at 10,000,000, because `State.nums` is dense (4
  bytes a number, gaps included). Every destination id is known up front
  (`<PREFIX>-<num>`), so ops use real ids, not `$refs`.
- **cutie's JSON lines are an input format, not only `qt export`'s
  output** (comment 1333: GitHub and Linear are recipes, T-243, in which an
  agent writes the file). Only `id` and `title` are required. Defaults:
  without a status, the only status of the line's `category`, or with no
  category the ready status; priority 2; no created_at, which is then left
  out of `meta.import`, so it matches on (source, id); a comment needs only
  its body. Decoding stays strict, and an unknown field fails on its line.
  The export's extra fields (`updated_at`, attachment metadata, comment ids)
  are accepted and ignored.
- **One project per import** (`--project`, required). A file with several
  source prefixes is refused. A reference to a ticket that isn't in the
  file (another project, a filtered export) is dropped and reported.
- **Order: ascending number.** A reference to a lower number goes in the
  create. A reference to a higher one (parent, depends_on, or a ticket link,
  which create resolves) is an `update` on the referrer, sent in the batch
  that creates its target. A ticket's group is its create, the edges aimed at
  it, and its comments, and a group never splits across batches. Batches stay
  under 500 ops and 3 MiB (the body cap is 4 MiB).
- **Checks before any write:** loops (depends_on and parent, every loop
  named), status and user mappings, strict-labels misses, and numbers at or
  below the destination's highest ticket. The project's next number isn't on
  the wire (`ProjectView` feeds `describe_workspace` and stays small), so a
  number freed by a deleted ticket gets past the check. Batches go in
  ascending order, so the server refuses such a number on the first create of
  the first batch (`next_num` in the error's extra), and nothing lands.
- **Resume:** each created ticket gets `meta.import = {source, id,
  created_at}`, merged into its meta (an earlier hop's key is
  replaced). A record whose (source, id, created_at) is already in the
  destination is skipped; created_at keeps two boards' T-1s apart. A failure
  leaves a prefix of the numbers imported, so the same command run again
  finishes (after fixing the file, when the error was in it: the failed
  batch landed nothing, so its tickets are still to create). What the server
  would refuse for size (title, body, a comment with its `Outcome:` line,
  meta with `meta.import`, a number over `MaxNum`) or as invalid (a blank
  title; a reporter, comment author or time that `engine.CheckAttribution`,
  create's and comment's own rule, refuses) is refused before any write
  instead, so a valid-looking file doesn't stop halfway.
- **Statuses** map by `--map-status`, then the same name, then the record's
  category, but only when the destination has exactly one status in it.
  Anything else is refused, because a guess would be silent.
- **People:** `--map-user` (a member, or `-`), then the same name if it's a
  current member. Any other assignee is unassigned and reported, never
  invented.
- **Attribution is kept** (comment 1335). Create takes `reporter` and
  `created_at`, and batch's comment op takes `author` and `created_at`.
  These are admin-only, like `num`. A name is 1-64 characters with no
  control characters, and not `me` or `-`; it needn't be a member. A time
  can't be in the future, or before 1970 (the store keeps Unix nanoseconds,
  which can't hold a date before 1678). The event's actor and time stay the importer and
  now, so the log and history stay true. `ticket.created` carries
  `reporter`/`created_at`, and `comment.added` carries `author`/
  `created_at`, only when they differ from the actor and the event time.
  Replay (`attributed`) and the web reducer use them when present and fall
  back to the actor and time, so older logs replay unchanged, with no
  migration (the columns exist). A comment's owner (who may delete it
  without admin) is its displayed author, as a reload from the table already
  gives. An attributed comment can't carry a live `outcome` (desk scores);
  the importer puts a source outcome in the text (`Outcome: passed`).
  `--map-user` maps reporters and authors too; an unmapped name stays as
  written, not the importer's. This replaces the earlier `From <author> at
  <time>:` prefix and `meta.import.reporter`.
- **Attachments** are not imported (the export carries metadata only); the
  import reports their count.

### Outcome comments (T-224)

Commander used to learn that a worker had finished its stage only by guessing.
Herdr's phase-done watcher said `FINISHED` once the agent had been idle for
20 s, so any worker that waited (on a review bot, on CI) looked finished while
it waited. Every stage skill already ends with one outcome comment, so that
comment now carries the signal, on the board. This works with any backend and
any agent.

- **`outcome` is optional on a new comment:** `passed`, `failed`, or absent
  for an ordinary comment. Any other value is `invalid`. Setting it is the
  author declaring this comment to be their stage's result, a report to
  whoever drives the ticket. Commander's own comments (plans, gate answers,
  close-out) never carry one. It is set through `POST
  /v1/tickets/{id}/comments` `{body, outcome}`, MCP `add_comment`,
  `qt comment --outcome passed`, or (since T-228) the batch `comment` op, so
  a stage's outcome and its hand-off (`advance`) can be one atomic batch.
  `comment.added` carries `outcome` only when it is set (and, since T-203,
  `agent`: the authenticating token's name, never a request field), and reads show it
  only when set, so existing comments, events and clients are unchanged. It
  replays (`engine/replay.go`), and `qt admin verify` compares it with the
  comment rows. The web UI shows a small badge on such a comment and doesn't
  set it.
- **Migration 0015** adds `comments.outcome` (`TEXT NOT NULL DEFAULT ''`).
  It bumps the workspace schema to 15. An older binary refuses a newer
  database, so rolling back to an image from before T-224 needs a restore
  from a backup taken before the upgrade.
- **The watch filter's pseudo-type `comment.outcome`.** In `types` (changes,
  watch, `wait_for_changes`, `qt watch --types`, webhooks) it matches the
  `comment.added` events that carry an outcome. The event delivered is still
  `comment.added`. It uses the existing filter, with no new parameter.
  **`exclude_actors` deliberately doesn't drop an event that
  `comment.outcome` matched**; `ids` and `project` still apply. This is
  intentional, not a bug. Commander shares its token with its workers, so
  `exclude_actors: me` hides their comments, and it wants exactly this:
  `types=comment.added,comment.outcome&exclude_actors=me` gives everyone
  else's comments plus anyone's outcome, its workers' included, in one
  stream. Its own side's comments are ignored unless they carry an outcome.
  A filter without `comment.outcome` behaves as before. We rejected waking
  commander on every worker comment: workers comment liberally (decisions,
  overlaps), and each wake costs a full-context turn for something commander
  already knows. The comment's kind carries the meaning, not its author.
- **Commander waits on outcomes.** `watch.sh` asks for
  `comment.added,comment.outcome` and prints `OUTCOME <event>` for an outcome
  comment (`COMMENT` for an outside one). Briefs and the stage skills (skill,
  review-loop, qa, pair, and since T-188 mr-review) say to post the one outcome comment with `outcome`,
  last, after the final commit. Pairing's hand-on message and its `OUTCOME`
  are acted on once, whichever arrives first.
- **The Herdr watcher's `FINISHED` is renamed `IDLE`**, and being idle is
  never a completion. The watcher keeps it for what the board can't see: a
  plan or question in a plain reply (OpenCode's `plan` agent), and a worker
  that stopped without its outcome. On `IDLE` commander reads the pane. A plan
  or question is a gate. A worker that stopped without its outcome comment is
  asked to post one. A worker waiting on something is re-armed as `--parked`,
  so it doesn't wake commander again every 20 s, and goes back to `--worker`
  on `RESUMED`. `BLOCKED` and `GONE` are unchanged.

### `fields=all` includes comments on a single-ticket read (T-246)

`all` used to leave comments out, because they cost a store read, and the
response said nothing about it: a ticket with 8 comments looked like one with
none. Agents read tickets that way and missed approved plans and stage
outcomes.

- **A single-ticket read with `all` returns the comments too**: `GET
  /v1/tickets/{id}`, MCP `get_ticket` and `qt get`, whose default is `all`.
  They have the same shape as with `+comments`. A caller that doesn't want
  them names the fields it does want (`+body`).
- **Lists never return comments.** `all` in a list is every other field
  (`engine.AllFields`), and the descriptions say so. `engine.ParseFields`
  takes what `all` stands for from its caller.
- **Why include them:** turns cost more than tokens. We rejected describing
  the omission, which relies on the agent reading the description, and
  returning a count of what was left out, which only prompts a second call.
  On our own board (2026-12-21, the 216 of 242 tickets with comments), a
  ticket's comments were 6.9 KB of JSON at the median, 31 KB at p95 and
  57 KB at most. The default summary is unchanged.

### Answering the merge request's review bot: mr-review (T-188)

After a merge request opens, a review bot (Cubic on this repo) reviews it, and
someone had to ask an agent to answer each round. The procedure worked out by
hand on PR #3 is now a served skill, `mr-review`.

- **A skill, not a commander reference file.** It is useful without
  commander: a person's agent after it opens a merge request, or a pairing
  session. Under commander it is one more worker, `mrr-<id>`, that close-out
  starts once the merge request is open. Commander keeps the lease and makes
  the final move, as it does for review-loop and QA. review-loop, the local
  review before the merge request exists, is unchanged.
- **Host-agnostic, with the specifics in a team rule.** The skills ship to any
  repo. *Merge request review* (default `none`) holds the bot, how its review
  starts, and the commands to wait, read, reply, resolve and read CI. Its
  value is what the skill defers to. Without the row, commander's close-out
  ends at the open merge request, as before. setup proposes the row when it
  finds a bot's config in the repo or its reviews on recent merged merge
  requests.
- **A clean pass may post no review.** Cubic posts only its check, so the
  worker waits on what says the bot finished the head, not on reviews
  alone. Wake events carry no details and miss anything that happened before
  listening started, so it re-reads the merge request after every wake. On
  this repo the rule polls the head's check runs every 30 s (capped at
  55 min) instead: `gh event listen` on `review.submitted` and
  `check_suite.status.changed` fired for none of Cubic's check, a push or
  thread replies on PR #35 (2026-12-13).
- **Cubic approves clean PRs (T-236).** `cubic.yaml` at the repo root sets
  `reviews.auto_approve_behavior: live` and `auto_approve: always`, so once
  no Cubic issue is left open (fixed, or its thread resolved or disputed)
  Cubic submits a real GitHub approval instead of only commenting. It reads
  the file from `main` only. `main` has no branch protection, so the
  approval is a signal on the PR, not a merge gate; the worker still waits
  on the check, as above.
- **Waiting.** With outcome comments (T-224), commander learns the worker is
  done from its outcome, not from it going quiet, so the wait doesn't have to
  keep the worker busy. The worker waits however its harness waits: Claude
  Code refuses a foreground sleep, so a background job is normal. Herdr's
  watcher counts a running shell as busy, so commander wakes on the outcome,
  or with `IDLE-WITH-SHELL` after 10 quiet minutes (it reads the pane and
  re-arms): about one wake per 10 minutes of waiting, never the `IDLE` and
  `RESUMED` pair. The approved plan preferred a blocking wait to save that
  pair, but a background wait never reads as `IDLE`.
- **Scope and cap.** The worker may push to the merge request's own branch
  only: it only adds commits, and never force-pushes, rebases, merges or
  pushes to the default branch. Merging stays with the human. At most 5
  rounds, like review-loop's passes. The outcome is `passed` when the bot has
  finished with the head, each of its findings is fixed or answered (a
  reasoned decline counts, so a round that pushes nothing can be ready), and
  CI is green. It is `failed` otherwise, with why: the cap hit, a CI failure
  the change didn't cause, a comment that needs a human, or a bot or CI that
  hasn't finished the head after an hour. Either result goes on
  to the rest of close-out (complete, or release under *Complete on merge*),
  and commander's report says ready or not ready.
- **commander's line budget.** SKILL.md was at its 650 lines. The story,
  judging rules and relay template of *Outside comments* moved to
  `outside-comments.md` beside it, read on the first `COMMENT` wake. The
  cursor, the no-CLI fallback and `cursor_reset` stay inline, because every
  arm needs them.

### commander's Claude Desktop backend (T-11)

The second backend, `backends/claude-desktop.md`, runs workers as Claude Code
sessions in Claude Desktop's Code tab, driven by the app's session tools
(`start_session`, `send_message`, `get_session`, `list_sessions`,
`stop_session`, `archive_session`). It is
detected by `CLAUDE_CODE_ENTRYPOINT=claude-desktop`. Workers are Claude Code
only. Probed against the app before it was written:

- **commander makes the worktree.** An app-made worktree belongs to one
  session and gets a prefixed branch name (`claude/<slug>-<suffix>`), which
  `qt`'s `branchID` doesn't read and which no later stage could share. So
  commander runs `git worktree add` under `<repo>/.claude/worktrees/` (the
  app's own location), and each worker starts there with `cwd`.
  Archiving such a session leaves the worktree and branch alone; teardown is
  `git worktree remove`.
- **The watcher reads the transcript.** The app has no CLI, so a shell
  watcher can't ask it for a session's state, and its own wake-ups come
  only once every worker it started is idle (one holding a question
  counts as idle). `claude-desktop-phase-done.sh` keeps the `watch.sh` contract by reading
  the worker's Claude Code transcript (`$CLAUDE_CONFIG_DIR/projects/<cwd
  slug>/*.jsonl`, the one whose title starts with the agent name):
  a last assistant entry with a `stop_reason` other than `tool_use` or
  `pause_turn` is at rest (usage limits and API errors end a turn with `stop_sequence`); a result
  that starts a background command, Monitor or agent, with no later
  `<task-notification>` or `TaskStop` for it, is a running shell. A
  `tool_use` with no result and no `call-started` (written once a tool
  really runs) is a gate, with two exceptions found in real transcripts:
  read-only tools never get a `call-started`, and a call can be queued behind
  a running one. So nothing is a gate while another tool runs, and only the
  dialogs (AskUserQuestion, ExitPlanMode) count at once; any other tool
  (but Agent) counts after the same call has waited 60 s, which 173 of 175 real calls
  with no `call-started` finished within. It parses only the bytes appended
  since its last sample. It can't report `GONE`; commander checks
  `list_sessions` instead. The
  transcript format is Claude Code's own, not a published interface: if it
  changes, this watcher is what breaks, and its tests pin the entries it
  relies on.
- **Every worker starts on the human's turn, on standby.** The app lets a
  session start another only on a turn the human typed into it: a turn
  that `watch.sh`, a side-session event or another session's message woke
  is refused, with or without a worktree (found in the live test on
  simple-crm). So on the command's own turn commander starts every worker
  the run needs, for each picked ticket, idle with a "reply standby"
  prompt, and later briefs each by `send_message`, which works on any turn.
  *Worktree setup* therefore holds back a ticket's first brief, not its
  workers' start: the setup job's exit is such a woken turn too.
  A spare per ticket covers conflicts and a re-dispatch. `commander auto`
  can't refill slots that way, so this backend refuses it, with or without
  ticket ids: every gate here is the human's. There is no
  liaison either (opening one is a start): an escalation is asked in
  commander's own session, and the human's reply is the decision.
- **One session plans and builds, and commander switches its mode.** A
  worker's plan dialog surfaces in commander's window, and there the app's
  auto mode approved a worker's ExitPlanMode with no one reading it. Telling
  the worker to leave plan mode itself is refused by auto mode as undermining
  oversight. So `impl-t12` starts in plan mode and puts its plan in its
  reply (`IDLE`); only once the human approves does commander post it, call
  `set_session_permission_mode` and send the build brief. In the T-28 live run
  that went through with no card (earlier probing saw one each time), so the
  human's approval of the plan is the gate, not the card. The worker is only
  told not to call ExitPlanMode, so commander also checks that it is still in
  plan mode, with an untouched worktree, before judging the plan. The first
  version used a separate planner and builder; the builder then started
  without what the planner had read.
- **A worker's question is answered through commander.** The app defers an
  AskUserQuestion: it ends the worker's run and holds the question, so the
  worker lists as idle. In the T-23 live run on simple-crm the human
  answered in commander's chat, which reached nobody until commander relayed
  it by `send_message`; that started the worker again. So commander puts
  the question to the human and relays the answer. The question never gets a
  result in the transcript, so the watcher drops a message's open calls once
  a later message appears. Permission prompts stay the human's, in the app:
  a message from another session is no approval.
- **Archiving needs the human's agreement.** `archive_session` is for a
  session the user has agreed to archive, and auto mode refused it on T-23,
  where nobody had asked them. On T-28 the human agreed up front and every
  archive went through. So commander asks at the plan gate, naming the
  workers. Without agreement it leaves them at rest, where they do nothing
  unless messaged, tears down, and names them in its report.
- **A gate the human answers is watched as `--gated`.** They may answer
  before commander has re-armed. `--parked` would miss that: it waits for a resting
  worker to resume, so a worker that had already gone on and finished its plan
  would never wake commander. `watch.sh --gated` runs the ordinary watch
  minus the one gate it is given the id of (`BLOCKED` prints it), so a second
  gate raised before the re-arm still fires. With only gated and parked workers it
  has no clock.
- **The worktrees stay out of the main checkout.** A repo that doesn't
  ignore `.claude/` would list `.claude/worktrees/` as untracked in the
  checkout commander must not touch, so the workspace step adds it to the
  repo's local `info/exclude`.

### commander's Orca backend (T-46)

The third backend, `backends/orca.md`, runs workers as agents in Orca terminals,
one Orca workspace per ticket, driven by the `orca` CLI. It is detected by
`ORCA_TERMINAL_HANDLE`. Like Herdr it is a terminal backend, so the agent
adapters apply unchanged, `auto` works, and the liaison is a terminal in
commander's workspace. Probed against Orca 1.4.218 with Claude Code, Codex and
OpenCode before it was written:

- **Not Orca's own orchestration.** Orca has Runs, Tasks and supervised
  workers that report `worker_done`. The board already holds that state, and
  a second reporting protocol in each worker's prompt would compete with the
  outcome comment. The backend uses worktrees and terminals only.
- **State comes from Orca's hooks, not the screen.** Orca installs hooks in
  each agent and reports `working`, `waiting` (with the tool: `ExitPlanMode`,
  `AskUserQuestion`) and `done` in `worktree ps`, plus `agentWait` in
  `terminal show`, which also catches some prompts it reads off the screen:
  the plan menu of older Codex versions, trust and update prompts. So
  `orca-phase-done.sh` matches no gate text for Claude Code or OpenCode.
  Codex 0.179 has two gates Orca 1.4.218 misses: its reworded plan menu (state
  `done`, no `agentWait`) and a question queued without waiting for the answer
  (`working` for good), so a Codex worker's screen is checked for both. The script
  also corrects two states. A
  Codex turn that died on an API error stayed `working` indefinitely; a working
  agent repaints within 0.1 s, so `working` with no output for 2 minutes
  is at rest. And a background job is `working` with the main agent `done` for
  Claude Code, but a plain `done` for others, so the footer's count is read
  before reporting `IDLE`.
- **A long plan is read from the agent, not from Orca.** Orca keeps 8000
  characters of a reply and a full-screen TUI has no scrollback: at a Codex plan
  menu 26 of a 70-step plan were readable. So the watcher prints the plan from
  Codex's session file, and OpenCode's last reply from its API.
- **OpenCode runs `--standalone`.** OpenCode 2's sessions share one background
  server, where Orca's status plugin runs with the environment of the terminal
  that started it. With two workers, the second one's question was reported on
  the first one's terminal. A private server per terminal fixes that, and still
  sees the sessions and plan-to-build switches made through the shared one.
- **Workers are found by title, never by a stored handle.** Orca's own
  guide says handles go stale when it restarts. A `--title` given at creation is overwritten by the agent's
  own title; `terminal rename` pins it, so commander always renames.
- **Orca makes the worktree, commander fixes the branch.** Orca can't open a
  terminal in a worktree it didn't make. But it may prefix the branch with the
  person's username, which `qt`'s `branchID` doesn't read, and given an existing
  branch's name it silently creates `<name>-2` from the base. Teardown
  detaches HEAD first, because `orca worktree rm` deletes a checked-out branch
  it judges merged.
- **A dismissed gate blocks the next prompt.** After `esc` on a plan dialog no hook
  fires, so Orca still holds the gate and refuses a text-plus-Enter prompt
  (`agent_prompt_blocked`). Sent as text and then a bare Enter, it goes
  through. Found in the live run on simple-crm.

### Acked writes are on the change feed (T-189)

The tenant publishes a batch's events to the watch hub before it acks the
batch's commands (it used to ack first). A caller whose write has returned
therefore finds it on `/v1/changes`, watch, `/v1/ws` and in `Hub.Last()`.
That is read-your-writes on the change feed, and an agent that writes and then
follows the feed can't miss its own event. Feeds still carry committed events
only: the publish comes after the commit and `commitN`, and a failed commit
publishes nothing. `Hub.Publish` is a short mutex section (append to the ring,
close and replace the wake channel) with no sends or callbacks, so it adds
nothing that can stall the writer before the acks. The old order flaked
tests that read the feed straight after a write, and the test-side waits they
had grown are gone. `TestPublishBeforeAck` pins the order with a slow
`Publisher`.

### Agent identity on leases: the token's name (T-190)

A lease records which of its holder's agents took it. Tokens minted from a
browser session act as their person, so before this every agent a person ran
held leases under one name, and the Agent View (T-187) could only draw one desk
per person.

**An agent's identity is its token.** A person mints one token per agent
("fizz", "honey") and each agent runs on its own token. `Authenticate` reads
the token's `name` into `model.Actor.Agent`, so the auth cache carries it, and
a claim stamps it on the lease as `agent`. The client sends nothing. An
identity is (holder, agent):

- A device login's token is named `<device> <client>`, which gives one
  identity per machine. An MCP app's token is named after the app.
- An unnamed token, a browser session, and a local board (`X-Cutie-As`, no
  token) leave `agent` empty: the person is the agent, as before.
- The same holder and the same token name are the same identity. Names are
  not made unique: the identity is only visual.
- Rotation keeps the name, so the identity carries over. Token names never
  change otherwise.
- **Every name is display text** (T-212): minted token, device, MCP client
  and project names alike, since leases show them to every reader and the
  MCP instructions render project names. One check,
  `model.CheckDisplayName`, says what that is: every character printable
  (`unicode.IsPrint`: no control, format, line-break, private-use,
  unassigned or non-ASCII space characters; Unicode tags, for one, carry
  text an agent reads but the UI doesn't show), bar the zero-width joiners
  U+200C/U+200D that emoji sequences (👩‍💻) and some scripts need, and at
  least one visible character (not a space or a joiner). Length limits stay
  with each name. A blank token name is no name; an MCP client name that
  fails registers as `MCP client`.

**`agent` is a label, never an authority.** Holder checks (heartbeat,
release, a hold-advance, deleting a leased ticket) stay on the principal, so
sibling agents of one person may still renew or release each other's leases.
"Tokens never create tokens" is unchanged.

**Wire:**

- `lease.acquired` carries `agent` only when it is set. Renew, release and
  expire are unchanged, and lease events still don't bump `version`.
- `LeaseView` (ticket reads, claim and advance results) and `BoardLease` (the
  snapshot) gain `agent,omitempty`, and so does the web reducer.
- Store migration 0013 adds `leases.agent` (`''` for none), so `qt admin
  verify` compares it through the snapshot.
- A hold-advance keeps the old lease's agent: a hold keeps the lease.
- `lease_held` errors and the claim refusal read `leased by brendan (fizz)`
  and add `agent` to the detail, so a sibling agent doesn't see its own name.

**Rejected:**

- *A per-request `X-Cutie-Agent` header*, set by `qt mcp --as` /
  `CUTIE_AS`: it works when sessions share a token, but it adds client
  input, a flag's second meaning on servers and per-session plumbing for
  something the token already says.
- *Agent principals* (`brendan/claude-3` as members): this redesigns
  membership and ownership, turns agents into assignable members, and still
  collapses sessions that share a token.

Commander runs on the token of the agent it is, so its leases carry that
token's name. Its workers never claim, so they need no identity of their
own.

**From the server (T-202).** `qt admin token add <workspace> <principal>
--name <name>` mints a named token the way the browser's Mint does, still
with no owner and no kind, as every admin-made token. qtsim uses it: each
worker agent runs on a token acting as one of the simulated humans (brendan,
maya, jon, by threes so each has both roles) and named after the agent
(`impl-eli`), so its leases read `maya (impl-eli)`. The commander and the
triage bot stay their own principals on unnamed tokens, so the floor shows
both kinds of desk, and the members are the humans plus those two.

### Agent avatars: assigned once, on the first lease (T-191)

Each agent identity (holder, agent; T-190) has an 8-bit avatar from a fixed
set of 50 hand-picked 8×8 sprites (`web/src/lib/avatars.json`: rows of `.`
empty, `#` body, `o` eyes, `m` mouth). The Agent View (T-187) draws desks
with them.

- **Assignment.** The first lease of an identity the workspace hasn't seen
  emits `agent.added` `{principal, agent?, avatar}` just before its
  `lease.acquired`, in the same command. Before this, an identity appeared
  only inside `lease.acquired`, on every lease, so no event marked its
  first; this one does. The avatar is random among the
  least used, so none repeats until all 50 are taken. Replay reads the event
  and never picks, so restore, rebuild and `qt admin verify` reproduce it.
  The `agents` table (migration 0014) is its projection.
- **Never changes.** There is no API to change an avatar. If one is added
  later, it will be a new event. A member who has never leased has no
  avatar: the UI draws its own placeholder, which is not one of the set.
  Removing a member keeps their avatars.
- **No backfill.** Identities from before avatars get theirs on their next
  lease. A lease held across the upgrade has no avatar until then. There
  was one deployment, so that one-time gap wasn't worth compatibility code.
- **Growing the set** means raising `engine.Avatars` with the sprites. The
  new sprites have never been used, so they join the least used, and nobody's
  avatar moves. A Go test pins the file's sprite count to the constant.
- **Wire.** The snapshot carries `agents` (`AgentAvatar`: `principal`,
  `agent` when set, `avatar` from 0, so 0 is sent). The desk score's
  passed outcomes are a separate read, `GET /v1/agents/passed` (T-203). `agent.added` carries no
  ticket. The web store answers `avatarOf(holder, agent)`, and
  `<AgentAvatar index>` draws a sprite.
- **Light and dark.** The body is drawn in `--ink` and the eyes and mouth in
  `--surface`. That makes a dark sprite with light features on a light
  ground, and the same face inverted on a dark one, in brutalist and Classic
  alike. The lime and blue eyes in the T-182 drafts were dropped because
  they didn't invert. Idle greys the body to `--muted-ink`.

**Rejected:** *hashing the identity's name to a sprite.* With 25 agents
over 50 sprites a duplicate is near certain, and adding sprites would
reshuffle everyone. *Assigning on `member.added`* doesn't fit either: agents
are tokens, not members, so a person who runs three agents is one member.
*Putting `avatar` on `lease.acquired`* would make the lease event
carry identity state and leave clients to work out which acquire was the
first.

### Agent View: the floor of desks (T-187)

`/agents` shows what each agent holds right now, and at which stage: draft B3
from T-182. It is derived from the board store only (snapshot plus
`/v1/ws`), with no API of its own, and it follows the project in view and
the filter bar as Board and List do.

- **The layout holds still.** Desks and wells are fixed, so the floor
  doesn't reflow as agents go busy and idle (T-187 comment 1093). An
  earlier busy-then-idle split, with more than six idle desks folding into
  a strip, moved desks and added or removed a whole row every time a qtsim
  agent paused between tickets.
- **Desks.** There is one per agent identity (a lease's holder and agent,
  T-190) that has ever leased (`board.knownAgents`, the identities with an
  avatar), plus any identity holding a lease before its avatar arrives. They
  are one list, A to Z by display name (the agent's name, else the
  holder's), and a desk never moves: one holding nothing greys out in place,
  and the list only grows when a new identity first leases. The exception
  is an identity with no avatar holding a lease from before T-191: its desk
  lasts only as long as that lease. A desk whose leases the filters all
  hide is not idle: it says how many are out of view. Current members with
  no desk (no avatar and no lease now, e.g. assignee-only people) are a
  strip of chips under the floor.
- **Wells** are the same on every desk, in board order: the ready status and
  every active-category status, leased or not, plus any other status (e.g.
  backlog) only while a lease in view sits there. A ticket's well is its
  status, which is its lease's status: a move releases the lease, and `hold`
  re-takes it in the new status.
- **Belt.** It shows the ready queue (`isReady` in the ready status, claim
  order). Only the blocks that fit are drawn; the count is the whole queue.
  It keeps its height when the queue is empty.
  The draft's "SHIPPED n" is gone: the snapshot has no done-at time and no
  history of moves into done.
- **Expiring** is LeaseBar's rule: under a fifth of the
  `renewed_at → expires_at` window left. The outline blinks in CSS steps.
- **Motion** (`web/src/lib/floor/motion.ts`). Each applied batch is diffed
  against the last. A move is classified from state alone:
  - claim: off the belt into a well;
  - hop: a well to another (a hold);
  - complete: the lease is gone and the status is in done;
  - hand-off: the lease is gone and the status moved, but not to done (no
    hold);
  - lapse: the lease is gone, the status is unchanged, and the old
    `expires_at` was at most a second away or had passed;
  - release: the lease is gone and the status is unchanged, otherwise.

  Each move has its own stepped animation (`steps()`, never eased), on
  `transform` and `opacity` only. The budget:
  - at most 16 moves in flight, and one over budget snaps;
  - a batch of more than 12 moves (a reconnect, a burst) snaps whole;
  - `prefers-reduced-motion` turns it all off, the blink too;
  - the belt closing its gap counts as one move, though it steps every
    block behind the gap.

  Desks themselves don't animate: a new agent's desk just appears. A pixel
  wipe that slid a cover across a desk as it went busy or idle was removed
  as nauseating.
- **Type.** The view's text uses `--pixel-font` (Silkscreen, 8-bit) in the
  cutie themes. Classic sets it to its own `--app-font`, so the view takes
  Classic's type.
- **Classic look.** Classic doesn't wear the 8-bit look at all (the
  canvas choices "avatars C, blocks B, glide"). The cutie themes are
  untouched, pixel for pixel. CSS decides everything but motion:
  - Each difference is a rule under `:root[data-theme='classic']`, or a
    Classic-only element that the cutie themes hide. No component reads the
    theme in script, so a switch in the theme menu (or Storybook's toolbar)
    restyles the view at once.
  - The floor sits on `--ground`. Desks, the legend, the belt and the
    strip are cards (1 px `--hairline`, `--radius`). The belt and each
    well's foot read like a board column's header: a category bar, the
    name, the count. Wells are rounded `--ground` troughs. An idle desk
    fades in place and says "Idle".
  - **Avatars** are the same 50 sprites, drawn smooth. `smoothPaths`
    (`$lib/avatars`) blurs every filled cell (eyes and mouth included) by a
    Gaussian of σ 0.45 cells, cuts it at 11/24 with marching squares (the
    canvas's `feGaussianBlur` and alpha threshold), and puts round dots on
    the eyes and mouth in the tile's colour. It is built once per sprite
    (about 2 ms), never an SVG filter per avatar. `AgentAvatar` draws both
    versions, and CSS shows one.
  - **Label blocks** are rounded (26% of the side), with an edge a shade
    darker than the fill, round centre dots for bug and docs, and diagonal
    stripes for chore. `LabelBlock` sets both sets of layers as custom
    properties, and CSS picks one.
  - **Motion glides.** `motion.ts` reads `<html data-theme>` as each batch
    starts to play. In Classic the same moves, durations and budget run
    eased out instead of stepped, along a smooth arc. Flashes fade, and a
    completion flashes `--live`, not lime. The "+1" is a green pill, and the
    expiring outline pulses smoothly.
- **Measured** with 20k tickets, qtsim at 20× (24 agents plus the
  commander), on a production build in headless Chromium, over 10 s:
  - `/agents`: 56 fps, p99 20 ms, no frame over 33 ms, with about 2k
    animations started. The board under the same load was 56 fps, p99
    22 ms. With reduced motion, `/agents` ran at 64 fps.
  - Main-thread time: 509 ms/s on `/agents`, 592 on the board and 376 on
    the list. Script time is about the same in all three, so the store
    is the cost.
- **Score.** Since T-203 a desk's big number is its score (passed stage
  outcomes on the tickets in view), not its lease count, and the "+1" pops
  when the score rises, not on a completion: see "Desk score" below.
- **Test data.** qtsim and `MockBackend` each run a `commander` agent that
  holds about 5 leases, sometimes 15–20, and moves them on with hold.
  qtsim's other agents run on named tokens of its humans (T-202), so their
  desks show an owner; the commander and triage bot are bare principals.
  `MockBackend.demo(move)` plays one move on demand for Storybook
  (*Views/Agent View*, Motion).

### Desk score: passed stage outcomes on the tickets in view (T-203)

The Agent View desk's big number used to be the leases it held in view, which
repeats what the wells already show. It is now the desk's **score**: the
stages that identity reported passed, **all-time, counted on the tickets the
view shows**. Filter the view by a sprint label (`sprint:12`) and each desk
shows that sprint's score. With no filter it is the identity's all-time total.
There is no daily reset (spec change, T-203 comment 1259; see Rejected).

- **What scores: a passed outcome comment** (T-224), one point each, credited
  to the identity that posted it, `(principal, agent)` as T-190 defines it.
  Each stage skill ends with exactly one outcome comment, so the outcome *is*
  the "finished a stage" event (T-203 comment 1233). Status changes, leases,
  hold-advances, CI's merge-time completion and human drags don't score.
  `failed` outcomes don't add to the number, but the projection keeps them
  (T-226, the sprint report, reads both).
- **Per stage, not per ticket, by design.** A solo agent that takes a ticket
  end to end as one stage scores 1 for it (each further stage it reports
  passed adds 1). A pipeline scores once per stage (implement,
  review, QA, MR review), spread across whoever did each. A team that splits
  agents by stage sees different numbers from one that runs agents across all
  stages. The Agent View's intro and the web UI guide say so.
- **`comment.added` carries `agent`**, the name of the token the request
  authenticated with (`tx.actor.Agent`, as on `lease.*`), only when there is
  one. **It is never a request field.** The comment input (REST, MCP
  `add_comment`, `qt comment`) has no `agent`, and strict input rejects one.
  Older events have none, so they credit the principal with an empty agent.
  `model.Comment.Agent` is `json:"-"`, so comment reads stay as terse as
  before.
- **Migration 0016** adds `comments.agent` (`TEXT NOT NULL DEFAULT ''`), the
  projection of that field. It bumps the workspace schema to 16. An older
  binary refuses a newer database, so **rolling back to an image from before
  T-203 needs a restore** from a backup taken before the upgrade.
- **Projection.** No new event type. The engine keeps every outcome comment
  in memory (`State.outcomes`: id, agent, time, passed), appended by the
  `Comment` op (with undo), by replay, and at load from the `comments` rows
  that carry an outcome. Who wrote one, and whether it is still live, come
  from the existing comment index, so a deleted comment, or a deleted
  ticket's, drops out with no extra bookkeeping. `Snapshot.Outcomes`
  (the live ones) puts it into what `qt admin verify` compares between load
  and replay. Verify also compares each comment row's agent with replay's.
- **Wire: the client filters.** `GET /v1/agents/passed` (read scope,
  `engine.AgentsPassed`) lists each identity with a passed outcome and its
  live passed outcomes as `[ticket n, comment id]` pairs, in comment id
  order, plus `seq`, the event they are current at. The filter is the
  board's own (`board.columns`: project, labels with `key:value` and
  `key:*`, search including the server's hits, assignee, reporter,
  priority, epic, hide epics), so the client counts a desk's pairs whose
  ticket is in the columns. The server can't evaluate that predicate the
  same way (the search is a union with a local title match), and a
  server-side count would need a request per filter change. `n` is the
  server's internal number, as on `BoardRow`, so the read also sends `ids`
  (`{"<n>": "<external id>"}` for each ticket the pairs name):
  `HttpBackend.passed()` resolves each pair to the UI's own number for the
  id (`$lib/ids`), the key the store and the stream use. A map kept from the
  snapshot's rows wouldn't do, since events never carry `n` and a ticket
  created after the snapshot couldn't be mapped. (Review pass 1 found the
  pairs used raw. The numbers only agree while no ticket has been deleted,
  which qtsim never does.) The comment id is what lets a deletion decrement
  live.
- **Lazy: the pairs are not in the snapshot** (decision, T-203 comment
  1268). They are all-time, and every board load (Board, List and Graph
  too) reads the snapshot, so carrying them there costs every view for the
  Agent View's sake. Measured on one qtsim workspace, as the browser
  receives it (`qt serve` gzips at `BestSpeed`):
  - with the pairs in the snapshot (21,827 tickets, 4,079 pairs): +51 KB
    raw and +22 KB gzipped over base 51ddb2c (6,094,639 / 684,344 B), about
    12.5 B raw and 5.5 B gzipped per pair. At 20k tickets × ~4 stages
    (80k pairs) that is about +1.0 MB raw and **+440 KB gzipped on every
    board load**, roughly +65%, over the ~300 KB bar. A denser encoding
    doesn't clear it: flat arrays come to about 420 KiB and flat with
    comment-id deltas about 350 KiB.
  - now, on the same DB as base (22,162 tickets): the snapshot is 6,178,023
    B raw and 701,395 B gzipped against base's 6,178,475 and 701,593 (base
    still sends its `passed_today` ints), so it is back to base size.
  - `/v1/agents/passed` at that data (4,918 pairs, 24 identities): 63,298 B
    raw, 26,218 B gzipped, before `ids` was added. At 80k pairs, about
    1.0 MB raw and about 425 KB gzipped. `ids` adds about 355 KB raw and
    108 KB gzipped at 20k tickets (synthetic, 4 projects), so **about
    1.45 MB raw and 0.55 MB gzipped, once, when the Agent View opens**, and
    nothing on the other views.
- **Live: the seq handshake.** The store keeps the pairs as `board.passed`
  (ticket n → comment id → identity) and bumps `passedRev` when they
  change. The floor's mount calls `board.wantPassed()`, which fetches them
  unless they are loaded or on their way. While the fetch is in flight the
  store holds the stream's `comment.added`, `comment.deleted` and
  `ticket.deleted` changes; when it lands it applies the held ones past the
  answer's `seq` and marks the pairs loaded. From then on `apply()` keeps
  them live, skipping any change at or before that `seq` (already counted).
  A `comment.added` with `outcome: passed` adds a pair, a `comment.deleted`
  (`{id, n}`) removes its own, so a deleted outcome stops counting at once,
  and a deleted ticket's pairs go with it. They stay live when the view
  closes, so reopening it fetches nothing. A history reset
  (`cursor_reset`) clears them and fetches again if an Agent View is open,
  else when one opens. A failed fetch retries after 5 s while the view is
  open. `buildFloor` tallies the pairs while it walks the columns, which it
  already does for the wells: one map lookup per ticket in view. A ticket
  that gains or loses the filtered label re-derives on the next batch like
  any other column change. Only an identity with a desk (an avatar, or a
  current lease) shows its score, and a desk kept up by a lease from before
  T-191 (no avatar) gets its whole score too, since the read lists every
  identity with a passed outcome. `MockBackend` serves the same read from
  its live comments.
- **Loading.** Until the pairs load a desk shows no number (its aria-label
  leaves the score out), rather than a 0 that would then rise. The batch in
  which they load counts as a change of view (`board.passedLoaded` is part
  of the floor's view key), so it snaps and pops no "+N".
- **UI.** The big number (`data-score`) is the score, and it stays on an
  idle, faded desk. The small line reads "3 held", plus "· 1 expiring" or
  "· 2 out of view". The aria-label is "name: N stages passed, M held" (or
  "idle"). **The "+1" pop moved from completion to the score:** a desk whose
  score rises pops "+1" (or "+n" when several land in one batch) and its
  number ticks, stepped in the cutie themes and glided in Classic. Reduced
  motion just updates the number. A fall (a deleted outcome, a ticket
  leaving the view) just updates. A change of view (a filter, the project)
  snaps like every other floor change, so switching to a sprint's label
  pops nothing. A completion keeps its flash and rise. Otherwise a solo
  agent's complete followed by its outcome would pop twice, and a "+1" with
  no change in the number would mislead. A rise counts against the batch
  and live budgets like a move.
- **Test data.** qtsim's implement agents post a passed outcome on hand-off.
  Its reviewers post passed when they approve and failed when they request
  changes. **Its commander posts none**, as commander never does: its stage
  workers do. `MockBackend` does the same, serving its pairs from its live
  comments, and `demo('score')` has a worker report a stage for Storybook.
- **Known limit.** Under commander every worker shares commander's token and
  agent label, so a commander-run team shows as one desk. Per-worker identity
  is out of scope. Only work since T-224 counts: earlier stages posted no
  outcomes.

**Rejected:** *counting status changes made by the lease holder* (the
ticket's first spec). It credits the wrong identity under `hold`, needs rules
for backward and no-lease moves, and a stage that is finished but waiting
still wouldn't count. *A per-day window* (the first build: `passed_today`
counted from the viewer's local midnight via `?day_start=`, zeroed at
midnight). A day is rarely the unit a team reviews; a sprint label in the
filter bar gives any window the team already marks, with no reset logic or
midnight edge cases. *A server-side filter on the snapshot* (send each
desk's count for the filters in view). Every filter change would need a
request, the search's local title match can't be reproduced on the server,
and the counts would go stale as tickets gain or lose a label. *One count
per ticket per identity* instead of pairs. It is smaller, but a
`comment.deleted` carries no author, so a deletion could only correct on
reload. *The pairs on the snapshot's `agents` records* (the second build):
about +440 KB gzipped on every board load at 80k pairs, paid by views that
never show a score (see "Lazy" above).

### Web UI for a local board: `qt ui` (T-199)

A local board's daemon serves `LocalHandler` (no tokens, admin scope, the
actor from `X-Cutie-As`) on a Unix socket only, and that stays true. `qt ui`
is a separate foreground process: it listens on TCP, serves the embedded UI,
and reverse-proxies `/v1` and `/v1/…` (WebSocket included) to the daemon's
socket. Nothing else is forwarded: not `/local/*` (the daemon's own info and
shutdown), not `/mcp`. The proxy drops the browser's `Cookie`,
`Authorization` and `X-Cutie-As`, and sets `X-Cutie-As` itself to the
`--as` / `CUTIE_AS` / `$USER` actor. A failed dial (the daemon idled out
while no tab was open) runs `ensureDaemon` and retries once. An open
`/v1/ws` is a request in flight and a hub watcher in the daemon, so it never
idles out under an open tab.

**The guard** (`api.LocalUIGuard`), because a loopback port is reachable by
every local process and, through DNS rebinding and CSRF, by any page in the
user's browser. In order:

1. **Host check.** The Host header must be the address `qt ui` bound
   (plus `localhost:PORT` when that is loopback). On a wildcard (`0.0.0.0`,
   `[::]`) it is any address of this machine's interfaces, its hostname, or
   `localhost`. A rebinding attack sends its own host name, so it stops here.
2. **Key exchange.** `qt ui` makes a 32-byte random key, held only in its
   memory, and prints `http://HOST:PORT/?key=…`. A GET outside `/v1` with
   the right key sets the cookie `cutie_ui_<PORT>` (the key; HttpOnly,
   SameSite=Strict, Path=/) and 303s to the same URL without the key. A
   wrong key is 403. The key is valid until `qt ui` exits, so a second tab
   or browser can open the same URL.
3. **The cookie** on every other request, else 401 (JSON under `/v1`, a
   short page elsewhere). The port is in its name because browsers don't
   scope cookies by port: `cutie_session` from a `qt serve` on another
   127.0.0.1 port, or another `qt ui`, must not collide with it.
4. **Same origin** (`sameOrigin`) on unsafe methods and on the WebSocket
   upgrade, as for cookie-authenticated requests on a server.

**Why a key, not a minted token.** A local board has no control database:
no tokens, sessions or identities (`errNoControl`). Reusing the hosted
session login would mean adding a token store to local boards, and a
credential that outlives the process, on disk. The key dies with `qt ui`.

**Why not `qt serve --db … --ui`.** That process is the auto-spawned daemon
that owns `LocalHandler`; giving it a TCP listener is what the invariant
forbids. Keeping TCP in a process that only proxies leaves the daemon's
boundary as it was: the socket's file mode.

**`--addr`.** Default `127.0.0.1:0` (loopback, a free port). No
`CUTIE_ADDR` default: a hosted server's environment must not put a local
board on the network. Any address that isn't loopback gets a large banner on
stderr before serving: the board is reachable from the network, the URL's
key gives admin, and plain HTTP carries the key and cookie in clear. On a
wildcard it prints a URL for every non-loopback, non-link-local IPv4
interface address (else every such IPv6 one, else the hostname), since
which one another machine can reach (LAN, VPN, a Docker bridge) is not
ours to guess, plus a `127.0.0.1` URL for this machine, which is the one
it opens in the browser.

**The UI.** `Me.local` (omitempty) is set when the server has no control
database, which only a local daemon lacks; the UI reads it from the
snapshot's `me` (`board.local`) and leaves out sign-out, Tokens, People,
Sessions, CI jobs and Audit, in both the desktop and phone layouts.
Projects, statuses, labels, webhooks and About stay. `/device` and
`/oauth/authorize` are not linked from the UI; opened by hand they show the
API's "a local board has no tokens or sessions" error.

### Content-Security-Policy on the web app (T-214)

Markdown from any write-scope token reaches every viewer through one
`{@html}` sink (`Markdown.svelte`), and DOMPurify there was the only XSS
control. The CSP is the second layer, so that a future DOMPurify or marked
regression is blocked rather than becoming stored XSS. Both stay pinned to
exact versions.

- **Enforced from the start**, not report-only first. The app is
  first-party end to end, and the smoke suite exercises every screen.
- **One source: `kit.csp` in `web/svelte.config.js`**, mode `hash`.
  SvelteKit hashes its own inline bootstrap script and writes the policy
  into index.html as a `<meta>` tag. `internal/ui` copies that tag's
  policy into a `Content-Security-Policy` header on index.html responses,
  plus `frame-ancestors 'none'`, which a meta policy can't carry. This
  covers `qt serve` and `qt ui` alike. A build without the tag gets only
  `frame-ancestors`, never a header that would block its scripts.
  `X-Frame-Options: DENY` stays for old browsers.
- **Policy:** `default-src 'self'`; `script-src 'self'` plus the bootstrap
  hash; `style-src 'self' 'unsafe-inline'` (Svelte and bits-ui set `style`
  attributes, and the concern is script); `img-src` and `font-src` `'self'
  data:` (assets Vite inlines); `connect-src 'self'`; `worker-src 'self'`
  (the graph layout worker); `object-src 'none'`; `base-uri 'none'`;
  `form-action 'self'`.
- **Uploads are never scripts.** `'self'` covers attachments, which any
  write-scope token can upload. A `<script src>` pointing at an uploaded
  `.js`, in a `srcdoc` frame (which inherits the policy), ran with the
  app's privileges until downloads stopped carrying a JavaScript type:
  they go as `text/plain`, and `nosniff` makes every browser refuse them
  as a script or worker (`servedType`, `internal/api/attach.go`).
- **`connect-src 'self'`, not `ws: wss:`.** `'self'` matches same-host
  ws/wss under CSP3. `ws: wss:` would allow a WebSocket to any host.
  Checked with WebKit 26.6 and Chromium 153: `/v1/ws` connects and live
  changes arrive.
- **No inline script in `app.html`.** SvelteKit hashes only the scripts it
  generates, and the fallback page is prerendered, which rules out nonces.
  Put such a script in `web/static/` (as `theme.js` is).
- **Guarded by the smoke suite.** The e2e `page` and `phone` fixtures fail
  any test whose page logs a CSP violation, and the first smoke spec checks
  the header. Attachments keep their own `sandbox; default-src 'none'`,
  and API JSON responses carry no CSP.

### HSTS from the app (T-210)

QA found a deployment serving the app and OIDC sign-in over plain HTTP,
with no redirect and no HSTS. The app now sends HSTS itself, so no proxy
has to add the header. A TLS-terminating proxy still has to say the
request was HTTPS, with `X-Forwarded-Proto: https`, as Caddy, Traefik and
ingress-nginx do by default (nginx needs `proxy_set_header`). Redirecting
HTTP stays the proxy's job.

- **`Strict-Transport-Security: max-age=31536000`** goes on every response
  to a secure request. `hsts` (`internal/api/http.go`) is the first
  server-wide middleware: `Handler()` ends by applying that list with
  `chain`, so it wraps every response the mux sends, unlike the per-route
  wrappers (`instrument`, `auth`, `strictQuery`, `capBody`). That covers
  the SPA, assets, the API and its errors, `/mcp`, the OIDC redirects and
  `/healthz`. "Secure" is `secure()`, the
  same TLS-or-`X-Forwarded-Proto: https` test as the cookie's `Secure`
  flag, so it needs no `--trusted-proxy`. A client spoofing the header
  only pins HSTS in its own browser.
- **Never for `localhost`, `*.localhost` or an IP address.** HSTS covers a
  host on every port, so it would force HTTPS on every app a developer
  runs there.
- **No `includeSubDomains`, no `preload`:** the app can't know what else
  lives under its domain. A team that wants either sets the header at its
  proxy, which replaces ours.
- **Plain HTTP gets nothing** (browsers ignore it there), so `qt ui`,
  local boards and `make run`/`make dev` are unaffected. The hand-off
  gate's 503 before the handler opens, and the internal `:9090` listener,
  don't carry it.
- **Not refusing or redirecting plain HTTP in the app**, even with OIDC
  configured: redirects belong at the proxy, and the app can't tell a
  deliberate plain-HTTP setup (`qt ui`, local development, a LAN-only
  install) from a mistake.
- **What a proxy must do** (user docs, OIDC guide "Behind a reverse
  proxy"): redirect http to https, set `X-Forwarded-Proto`, preserve
  `Host` (the same-origin check), and pass `Content-Security-Policy`
  (T-214) and `Strict-Transport-Security` through.

### Renamed to cutie (T-97)

The product was quick-ticket; it is **cutie** (always lowercase, cutie.sh,
GitHub `cutie-hq`, module `github.com/cutie-hq/cutie`). It was renamed before
publication, so it ships with no legacy.

- **The rule: the app is cutie, and `qt` is only its binary's short name.**
  The binaries (`qt`, `qtload`, `qtchaos`, `qtsim`, `qteval`), every command
  and flag, and the `qt-cli` device-login label keep `qt`. Everything else
  that names the app says cutie: env vars, headers (`X-Cutie-*`), cookies
  (`cutie_session`, `cutie_oidc`), `.cutie/`, `~/.config/cutie`, the MCP
  server (`cutie`, so `mcp__cutie__*` and `cutie:<skill>`), the settings
  files (`CUTIE.md`, `CUTIE.local.md`: uppercase, like `README.md` and
  `AGENTS.md`), commander's scripts dir, metric names (`cutie_*`)
  and the web UI's storage keys (`cutie.*`). The rail's `qt` badge stays: it
  is the wordmark.
- **Env vars left `QT_*` for `CUTIE_*`.** The Qt toolkit owns `QT_*`: it
  reads dozens of those vars, Linux desktops set them, and `QT_VERSION`
  already clashed. Qt ships no `qt` binary, so the command clashes with
  nothing.
- **Prefixes.** Secrets that can leak carry the full name so scanners can
  match them: API tokens `cutie_`, webhook secrets `cutiewh_`. Opaque ids
  carry `c` where they carried `q`: sessions `cs_`, device codes `cd_`, OAuth
  clients `cc_` and codes `co_`. `ws_`, `idn_` and `cp_` name their type and
  stay.
- **No residual.** The code keeps no trace of the old names: no fallbacks, no
  dual-prefix checks, no migration or cleanup code. Old `qt_` tokens and
  `qs_` sessions fail the prefix checks; `qt mcp setup` adds a `cutie` entry
  and leaves a `quick-ticket` one alone; `setup` no longer knows the old
  skill names. Existing setups were migrated by hand (CI variables, tokens
  re-minted with `qt admin token`, client configs). There is **no data
  migration**: nothing stored holds the product name (tokens and sessions
  are hashes), and rows minted earlier keep their old prefixes as data
  (`qc_...` clients, `qtwh_...` secrets), which nothing parses. Applied
  migrations keep their SQL comments.
- **The board skill is `skill`** (`skills/skill`, `cutie:skill`,
  `skill://skill/SKILL.md`), not `cutie:cutie`, which would repeat itself.

### Deploy hand-off (writer lock)

A deploy should be invisible to connected agents. This is not the multi-node
HA of §7.2 (fenced leases, router, standby): one server still owns the data
directory, and the work is only about handing it from the old process to the
new one without dropping requests.

- **Writer lock.** `qt serve` takes an exclusive `flock` (`LockFileEx` on
  Windows, which has no SIGTERM hand-off: see "Windows (T-254)") on
  `<data>/server.lock` before it opens `system.db` or any workspace, and
  holds it until every workspace and the control DB are closed (the lock is
  the last thing released; the kernel drops it if the process dies). The
  holder writes `pid N host H` into the file, and a waiting server logs it.
  Two servers on one data directory therefore never write at the same time,
  whatever the orchestrator does. This is the same election local boards
  use (`.cutie/db.lock`).
- **Listen first, hold requests.** The newcomer binds its listeners at once
  and waits for the lock; a gate (`cmd/qt/handoff.go`) holds each request
  until the server has opened the data, then serves it. A request still held
  when `--handoff-hold` (default 15 s, counted from when the server started
  waiting) runs out gets `503 unavailable` with `Retry-After: 1`.
- **Readiness means "send traffic here".** `/readyz` on the internal
  listener is 200 while serving *and* while waiting within the hold window,
  503 while draining and once waiting has outlasted the hold (then it isn't
  a hand-off but two replicas, and the one serving should take the
  traffic). `/healthz` stays a plain liveness check. Readiness can't wait for
  the lock: with one replica, a rolling update that waits for the new pod to
  be ready before stopping the old one would wait forever, and stopping the
  old one first (`maxUnavailable: 1` or `Recreate`) puts the image pull and
  start in the gap.
- **Orchestrator shape.** Kubernetes: `RollingUpdate` with `maxSurge: 1,
  maxUnavailable: 0`, readiness on `/readyz` every second, and a `preStop`
  sleep of 3 s (the native `sleep` action: the image has no shell). The new
  pod is pulled, started and routable before the old one is stopped; the
  old one keeps serving through the sleep while the ingress drops it, then
  drains (streams are cut after 1 s and resume by cursor) and releases the
  lock, and the held requests go to the new one. The sleep is not optional:
  without it the ingress keeps routing to the old pod after it stops
  listening (502s, and requests that hang on a vanished pod IP). Both pods
  must share the volume, so this needs one node (or ReadWriteMany local
  storage); a volume that moves between nodes has to `Recreate`.
- **Rollback hazard.** An image from before this change ignores the lock and
  has no `/readyz`. Under the rolling strategy it would open the data next
  to the running server, so rolling back past it needs `Recreate` first.

Measured on a single-node microk8s with Traefik v3 (four clients, each
reading or creating a ticket every 25 ms through the ingress, during
`kubectl rollout restart`):

| Strategy | Failed requests | Held | Writes acknowledged = written |
|---|---|---|---|
| `Recreate`, readiness `/healthz` every 5 s (before) | 653 (502/503 for 4.2 s) | none | yes |
| rolling + lock, no `preStop` | 14 × 502, 4 hung 30 s | ~1 s | yes |
| rolling + lock, `preStop` 1 s | 6 × 502, 4 hung 30 s | ~1 s | yes |
| rolling + lock, `preStop` 3 s (three runs) | **0** | one request per client, 2.7–3.1 s | yes (`qt admin verify` clean) |

Before, a real deploy is worse than the restart measured, because the new
image is pulled inside the gap. Now the pull happens before the old pod is
stopped. The cost is one request per active connection that waits about 3 s,
once per deploy. MCP sessions are in memory and do not survive the
hand-off; clients re-initialize on the 404, as they already do after the
30-minute session timeout.

### Releases (semver, on demand) and edge images

Releases are semver tags `vX.Y.Z`, starting at `v0.10.0` (T-171), and a
maintainer cuts them by hand: `git tag v0.10.0 && git push origin v0.10.0`.
The tag runs `.github/workflows/release.yml`. GoReleaser (`.goreleaser.yaml`)
builds `qt` with the UI embedded and stamps `0.10.0` (no `v`, no hash). It
publishes on the GitHub release:
- `cutie_{linux,darwin}_{amd64,arm64}.tar.gz` and
  `cutie_windows_{amd64,arm64}.zip` (T-256), with `checksums.txt`;
- `cutie_linux_{amd64,arm64}.{deb,rpm}`, which install `/usr/bin/qt`;
- the `cutie` cask in `cutie-hq/homebrew-tap`;
- the `cutie` Scoop manifest in `cutie-hq/scoop-bucket` (T-256).

File names carry no version, so `.../releases/latest/download/<name>` is a
stable link, which `install.sh`, `install.ps1` and the quick start use. Then the image job
pushes `:X.Y.Z`, plus `:X.Y` and `:latest` unless the tag has a hyphen (a
prerelease). `go install …@vX.Y.Z` also works, with CGO and `-tags
sqlite_fts5`, but it gets no web UI, because `internal/ui/dist` is build output.

**Why one macOS runner.** `mattn/go-sqlite3` needs CGO, so GoReleaser can't
cross-compile on its own, and free GoReleaser can't merge builds from several
runners. A spike showed that zig cc links Linux fine but can't link darwin:
Go's runtime, `crypto/x509` and `net` need `CoreFoundation`, `Security` and
`libresolv` from Apple's SDK. Using the SDK off Apple hardware
(`goreleaser-cross`) conflicts with Xcode's license. So the release job runs
on `macos-latest`. Xcode's clang builds darwin amd64 and arm64
(`MACOSX_DEPLOYMENT_TARGET=12.0`), and zig cc builds linux against glibc
2.28, which runs on RHEL 8+, Debian 10+ and Ubuntu 20.04+.

zig cc also builds windows (T-256): `-target {x86_64,aarch64}-windows-gnu`
links qt with mingw-w64 against the UCRT, which Windows 10 and later carry
(the binaries import only `api-ms-win-crt-*` and `KERNEL32`). It needs no
extra flags, and its PE output has no debug sections with `-s -w`, so no
strip flag either. Windows is a build entry of its own (`qt-windows`), so
the linux and darwin build stayed byte for byte as it was. Building on the
same runner keeps one GoReleaser run and one `checksums.txt`. A Windows
runner with MinGW gcc (what `test-windows` uses) was the fallback, but its
zips would have had to join the release from a second job. windows/arm64 is
built, not run, like linux/arm64: Windows on ARM runners aren't a cheap
option while the repo is private.

Linux uses glibc, not musl: SQLite's C code allocates through libc, and
musl's malloc is slower under churn. zig's linker keeps debug info despite
`-s`, so linux builds also pass `-Wl,--strip-all` (42 → 32 MB). darwin
binaries are unsigned until there's an Apple Developer account. The cask
clears the quarantine flag in `postflight_steps`, and a `curl` download is
never quarantined. A pull request that touches the release config runs
`goreleaser release --snapshot` on the same runner and checks that the
darwin binaries start and that arm64 is signed (ad hoc). Its
`snapshot-windows` job takes the windows zips to `windows-latest`. There
`install.ps1` installs one under Windows PowerShell 5.1, and `qt` makes a
local board, writes, reads, searches (FTS5) and serves its embedded UI
through `qt ui`. Then `install.ps1` runs again under PowerShell 7 while
`qt ui` runs: an upgrade over a running `qt.exe`.

The cask sets `zap trash:` (qt's config directory). Without it, GoReleaser
2.20 writes `zap :not_required`, which Homebrew 6 rejects as invalid. The
secrets are `HOMEBREW_TAP_TOKEN` and `SCOOP_BUCKET_TOKEN`, in the `release`
Environment. Without `SCOOP_BUCKET_TOKEN` (unset or empty), the Scoop
publisher skips (`skip_upload` is true) and the rest of the release goes
on; with it, `auto` keeps prereleases out as for the cask. A snapshot never
evaluates `skip_upload`, so T-256 proved each case with real runs against a
throwaway repo.

**install.ps1** (T-256) is install.sh for Windows, served beside it at
`https://cutie.sh/install.ps1` (`irm ... | iex`). It runs in Windows
PowerShell 5.1 and PowerShell 7, and it is ASCII only, because 5.1 reads a
script without a BOM in the ANSI code page. It throws instead of exiting, so
a failure under `iex` leaves the window open. It checks the zip against
`checksums.txt` and runs `qt.exe --version` before it replaces anything.
Then it puts `qt.exe` in `%LOCALAPPDATA%\Programs\cutie\bin`, moving a
running one aside, since Windows won't overwrite a running program. Last, it
adds the folder to the user PATH in `HKCU\Environment`, keeping
`REG_EXPAND_SZ`; `[Environment]::SetEnvironmentVariable` would expand the
`%VAR%` entries already there. Windows binaries aren't code-signed yet.

**Edge images.** Every merge to `main` that passes the tests pushes
`:edge` and `:<short sha>` (the `image` job in `ci.yml`), for deployments
that want every merge as soon as it lands. Its stamp is
`git describe --tags --match 'v[0-9]*' --always`, e.g.
`v0.10.0-3-gabc1234`: the last release and how far past it. The job is in
the `image` concurrency group. GitHub keeps one running and at most one
pending run per group, so in a burst of three merges the middle one is
skipped, though the next image contains it. An older merge whose tests
finish last pushes `:edge` last, until the next merge. Re-running the newest
run on main repairs it.

**Before T-171**, every merge was tagged CalVer `YYYY.MM.DD.N` and pushed
`:latest`. Those tags and their empty releases stay. No new ones are made,
and `ignore_tags` can't skip them (it matches exact tags), so a snapshot run
on a pull request reports one as "not semver" and goes on.

### Windows (T-254)

`qt` builds and runs on Windows: the CLI, `qt serve`, local boards, `qt ui`
and `qt mcp`. No one on the team has a Windows machine, so the
`test-windows` CI job on `windows-latest` (`go vet`, `go test -race`) is the
only test bed, and core functionality, not development parity, is the bar.
What differs lives in `cmd/qt/osdep_windows.go`; `osdep_unix.go` holds the
Unix side, unchanged.

- **Locks.** The daemon election (`.cutie/db.lock`) and the server writer
  lock (`server.lock`) take `LockFileEx` where Unix takes `flock`, on one byte
  far past the end of the file: Windows locks are mandatory, and a lock over
  the pid stamp would stop other processes reading it.
- **The daemon** starts detached (`DETACHED_PROCESS`, its own process group)
  where Unix uses `Setsid`. Windows can't remove a file a process holds open,
  so a board can't be deleted under its running daemon: stop it first (it
  exits after 15 min idle). `stopDaemon` waits for the process to exit, not
  only for its lock. The "daemon follows its file" exit (T-105) can't happen
  there.
- **The no-token socket stays the user's own.** Windows ignores file modes
  and has no umask, so the daemon gives the socket's directory a protected
  DACL with one entry before it opens the db or binds: full control for the
  process's user SID, inherited by everything created inside it (db, WAL,
  lock, log, blobs and the socket). If the DACL can't be set (a `.cutie`
  someone else owns), the daemon refuses to start. AF_UNIX on Windows checks
  the socket file's DACL on `connect`, so other users can't reach the
  socket. Administrators can still take ownership, as root can on Unix. That
  directory is always cutie's own: the socket goes next to the db only in a
  `.cutie/`; a `--db`/`CUTIE_DB` elsewhere, or a path too long for a socket
  (108 bytes), puts it in `%LOCALAPPDATA%\cutie\` (the folder asked of
  Windows, not read from the environment, as T-158 needs). A db outside
  `.cutie/` is as private as the directory the user put it in. CI checks the
  DACLs (`TestLocalBoardOwnerOnly`); with one user on the runner, it can't
  check the refusal itself.
- **The deploy hand-off is unsupported on Windows.** `qt serve`'s hand-off
  ("Deploy hand-off" above) starts when the deploy sends the old server
  SIGTERM, which Windows can't send to another process, so a deploy there
  can't drain the old server. (A Ctrl+C in the old server's own console
  runs the same drain; the writer lock still keeps two servers from writing
  at once.) `TestServeHandoff` skips there. Ctrl+C and closing the console
  stop any `qt` cleanly.
- **Blob store.** `syncDir` does nothing: Windows can't flush a directory
  handle, and NTFS journals its metadata.
- **Line endings.** `.gitattributes` keeps every checkout LF. qt embeds and
  byte-compares skills, templates, `scripts.sha256` and `docs/openapi.json`,
  and Git for Windows' `autocrlf` would otherwise write CRLF.
- **Not on Windows:** `qtchaos` (SIGSTOP/SIGCONT) isn't built there.
  Commander's scripts and its Herdr and Orca backends are bash and Unix
  tools: run commander from WSL or Git Bash. Releases carry Windows zips,
  `install.ps1` and a Scoop manifest (T-256, "Releases" above); `go install`
  also works, with CGO and a MinGW-w64 gcc.
- **Tests skipped on Windows,** each with its reason: `TestLocalReinit` and
  `TestLocalDaemonExitsWhenBoardGone` (a board deleted under its daemon;
  built on Unix only), `TestServeHandoff` (SIGTERM), the `qt mcp setup` tests
  that use `mcpsetuptest.Sandbox` (`#!/bin/sh` fake clients, and `HOME`
  doesn't move a Windows home; T-255), `TestCanonDBBeforeBoardDir` only when
  the runner can't make a symlink, and the commander script tests (already
  `!windows`). The S3 blob tests skip for want of SeaweedFS.
- **The CI toolchain.** mattn/go-sqlite3 and `-race` need gcc: the job
  installs MSYS2's MINGW64 gcc with `msys2/setup-msys2` (pinned; `-race` needs
  a mingw-w64 runtime of 8 or later) and puts it first on PATH rather than
  trusting the image's. It sets `TMP`/`TEMP` to the runner's short temp dir,
  which keeps test sockets under 108 bytes and avoids 8.3 names.

### Live demo: demo.cutie.sh (T-259)

https://demo.cutie.sh is the web UI on its in-browser simulator
(`MockBackend`), published as static files. Every visitor gets their own
board, seeded and worked by simulated agents in their own tab. They have full
write access to it, and nothing they do leaves the browser: the page makes no
request but for its own assets (and its CSP allows no other origin). A reload
starts a fresh board.

- **Build.** `make demo` runs `npm run build:demo`, which is the usual
  `vite build` with these variables:
  - `VITE_CUTIE_BACKEND=mock`, as in `npm run dev:mock`;
  - `VITE_CUTIE_DEMO=1`, which turns on the demo's banner and hiding;
  - `CUTIE_WEB_OUT=build-demo`: the adapter writes to `web/build-demo`, never
    to `web/build`.

  It then copies `index.html` to `404.html`. The base path is empty, because
  the demo has its own origin. GitHub Pages serves `404.html` for every
  unknown path, so a deep link or a reload (`/graph`, `/tickets/PLAT-12`)
  boots the SPA at that URL, with a 404 status that the app ignores. `demo`
  in `lib/demo.ts` is a literal comparison of the env var, so Vite folds it to
  `false` in every other build and qt's embedded UI holds none of it. ci.yml
  checks that after `make test-web`: the banner text must not be in
  `internal/ui/dist`.
- **What a server would do.** The demo hides it, rather than faking more of
  it:
  - Settings keeps projects, statuses, labels and About.
  - Agent tokens, people, sessions, CI jobs, the audit log and webhooks are
    hidden on desktop and phone: the hosted sections a local board already
    hides, plus webhooks (a destination URL and a signing secret mean nothing
    without a server).
  - `/signin`, `/device` and `/oauth/authorize` go straight to `/board`
    before any API call.
  - Sign-out is already hidden under the simulator. Its simulator controls
    (pause, burst, dropped connection) stay.
  - About shows the release the demo was built from: the mock reports the
    UI's own build stamp as the server version.
- **Banner.** On every view, phone and desktop alike, it sits in the page flow
  above the app. Its measured height is `--demo-top` on `:root`; the app
  shells and the fixed ticket surfaces (`TicketPanel`, the phone's
  `TicketPage`) start below it. Outside the demo the variable is unset, so it
  is 0. ✕ hides the banner for the browser session (sessionStorage). Its link
  goes to the quickstart on cutie.sh.
- **Size: 5,000 tickets**, the simulator's default, measured on the static
  build in Playwright's Chromium:
  - The phone setup is a 390×844 touch viewport with a CDP CPU throttle of 4×
    (about 3.6× slower on a loop benchmark), and 6× for the largest size.
  - The metrics are rAF intervals with the agents running, a fast scroll of
    the phone's Backlog column, list and graph, plus long tasks and
    main-thread busy time (CDP `TaskDuration`).
  - 500, 1,000, 2,000 and 5,000 all held 60 fps at 4× (p95 ≤ 16.8 ms, no
    frame over 33 ms). At 5,000: ready in about 0.65 s, main thread 6% busy,
    a 12 MB heap.
  - At 6×, 5,000 kept list and graph clean. The board had 0.2% of frames over
    33 ms (one 170 ms task at boot), and was ready in about 1.1 s.
  - The board views are virtualized, so the size hardly costs anything. The
    rule was the largest size that held 60 fps on the throttled phone.
  - `VITE_CUTIE_DEMO_TICKETS` overrides the size in a demo build, to
    re-measure (`lib/demo-config.ts`, unit-tested with `npm run test:unit`).
- **Deploy: on release, from the tag.** The demo shows the latest release, not
  main.
  - In release.yml, `demo-build` builds it from the tag on its own runner,
    with no secret near npm's install scripts, as goreleaser builds the UI.
    It then runs `scripts/deploy-demo.sh` as a dry run, which checks the build
    (the fallback and the banner) and stages the commit.
  - `demo-deploy` needs goreleaser and demo-build, and skips prereleases
    (`-` in the tag). It also skips a tag that isn't GitHub's latest release
    (`releases/latest`), so a re-run of an older tag, or an older tag's run
    that finishes after a newer one, never puts an older demo back. It runs the
    same script with `--push`: one orphan commit
    of the build, plus `CNAME` (demo.cutie.sh) and `.nojekyll` (Jekyll would
    drop `_app/`), force-pushed to the `gh-pages` branch of `cutie-hq/demo`.
    That is a second repository because a repository has only one Pages site,
    and cutie.sh is the main repository's.
  - The push authenticates with `DEMO_DEPLOY_TOKEN`, a fine-grained token with
    contents: write on cutie-hq/demo only. It lives in the `demo` Environment,
    which accepts deployments from `v*` tags only, so no pull request run can
    reach it. Without it the job fails, saying so.
  - Pull requests never deploy. Those that touch release.yml or the script run
    demo-build, so everything up to the push runs. The deploy job itself can't
    run there, because its Environment refuses anything but a tag. site.yml
    also builds and dry-runs the demo on pull requests and main when `web/`
    changes.

### Analytics on cutie.sh (T-262)

cutie.sh and its docs carry hosted Plausible, which is cookieless and
collects no personal data, so it needs no consent banner. Plausible keeps
page views (URL, referrer, browser, OS, device, location down to the city),
scroll depth, engagement time and three goals. It can also record outbound
links, file downloads and form submissions: switches in the site's Plausible
settings, not in the tag, and on by default. The site sets no cookie and
keeps nothing itself. `/privacy/` (`site/src/pages/privacy.astro`, T-266)
tells visitors this; change it when what is collected changes.

- **Production only.** `site/src/components/Analytics.astro` renders
  Plausible's per-site tag, as given, only when the build has
  `CUTIE_SITE_ANALYTICS=1`. site.yml sets it on the build that deploys (a
  push to main), so `make site`, `make site-dev` and pull request builds send
  nothing. The site's two heads include it: the Starlight `Head` override
  (every docs page) and `layouts/Home.astro`.
- **Goals** (home page only): `Install tab` (props `tab`), `Install command
  copied` (props `tab`) and `Try demo`. The home page ships no JavaScript of
  its own, so they come from one inline script in the same component that
  listens on `document`, not from `Home.svelte`. The stub queues them until
  the script loads. Their names must match the goals in Plausible's
  dashboard.
- **Never on the demo or in qt.** The demo promises that nothing leaves the
  browser. `scripts/deploy-demo.sh` refuses a build that mentions
  `plausible.io`, and ci.yml checks `internal/ui/dist` for it. site.yml checks
  that a production build has the tag on the home page and the docs, and that
  any other build has none.
- No CSP: the site sets none. If it ever does, it must allow `plausible.io`.

### Link previews (T-269)

A link to cutie.sh, its docs or the demo unfurls (iMessage, Slack, X,
LinkedIn) with one 1200×630 card in the home page's one-bit look: the logo,
the hero headline and the three pillars on a dithered band.

- **The card** is `site/public/og.png`, served at `https://cutie.sh/og.png`.
  `site/scripts/gen-og.mjs` draws it with Satori (text as outlines, from the
  site's own `@fontsource` fonts) and renders it with resvg. After changing the
  card or the headline, run `cd site && npm run gen:og` and commit the PNG; the
  build runs neither.
- **The site** sets `og:image` (absolute, with its size and alt) and
  `twitter:image` from `components/SocialImage.astro`, in both heads:
  `layouts/Home.astro` (the home page and `/privacy/`), which also sets
  `twitter:card`, and the Starlight `Head` override, where Starlight already
  sets `twitter:card` and the other `og:` tags.
- **The demo** is a client-only SPA, and crawlers run no script, so the tags
  must be in its static `index.html`. `web/src/hooks.server.ts` adds them
  (its own `og:title`, `og:description` and `og:url`, and cutie.sh's card)
  while adapter-static renders that page at build time, only when `demo`
  (`lib/demo.ts`) is true. qt's embedded UI, a private admin UI, gets none.
  `scripts/deploy-demo.sh` refuses a demo build without `og:image`, and
  ci.yml checks `internal/ui/dist` has none. The page never fetches the
  image itself, so the demo still makes no request off its origin.
- Apps cache a link's preview, some for days: a changed card shows on links
  they haven't seen yet, or once their cache expires (LinkedIn's Post
  Inspector refreshes it on demand).

### Measured (laptop: Ryzen 7 7840HS, consumer NVMe, loopback)

`qtload`, 32 agents + 4 readers, 5,000 tickets in chains of 5, all
invariants verified from the event log:

| | `--sync full` | `--sync normal` |
|---|---|---|
| Throughput | ~4,400 tickets/s (~8,800 writes/s) | ~9,300 tickets/s (~18,600 writes/s) |
| claim p50 / p99 | 3.5 ms / 6.0 ms | 1.4 ms / 3.8 ms |
| complete p50 / p99 | 3.0 ms / 5.0 ms | 1.3 ms / 4.2 ms |
| get p50 / p99 | 0.1 ms / 1.3 ms | 0.3 ms / 1.8 ms |
| Default ticket read | 105 bytes ≈ 26 tokens | same |

Reads meet the 5 ms p99 target. Writes with `full` are bounded by the
disk's fsync (~1.5 ms here; a write waits for the in-flight commit plus its
own); NVMe with power-loss protection fsyncs in tens of microseconds and
should bring `full` under target — to be measured on real hardware.
Crash test (`kill -9` mid-load): 0 of 512 acknowledged writes lost.

### Benchmarks (`make bench`)

Per-operation baseline for spotting hot-path regressions. It runs on demand
only, never in `make test` or CI (see AGENTS.md). The benchmarks are in
`internal/api/bench_test.go`. Each one seeds a 5,000-ticket workspace (60%
done, 10% in_progress, 30% todo, chains of 5), then runs one op
sequentially, so the numbers are per-op, single-request latency with no
group commit across writers: each write waits for its own commit. The
first six run in-process through the service layer; the `HTTP*` pair are
full round trips over `httptest` loopback with keep-alive. The database is
real SQLite in `b.TempDir()` with sync full. By default that is `/tmp`,
which is tmpfs here, so fsync is free and the in-memory numbers measure
CPU work (engine apply, the SQLite commit, the event log) rather than the
disk. Setting `TMPDIR` to a directory on disk gives the on-disk numbers,
which include fsync.

Baseline taken 2026-12-09 at commit `8d714cf` on a quiet machine (no other
agents, builds or tests running; load average 0.8–1.5 during the runs,
most of it the benchmark itself). Machine: Ryzen 7 7840HS (16 threads),
consumer NVMe, Go 1.26.0. Method: `make bench BENCHFLAGS=-count=10` twice,
once with the default `TMPDIR` (in memory: tmpfs) and once with
`TMPDIR` on the home filesystem (on disk: btrfs on LUKS, NVMe), each
summarised by the pinned benchstat (medians). In-memory spread is at most
±4% (HTTPGet ±20%); on-disk p99 spreads up to ±17%. B/op and allocs are
from the in-memory run and match on disk to within 8% and 4 allocs.

| Benchmark | ns/op (mem) | p50 (mem) | p99 (mem) | p50 (disk) | p99 (disk) | B/op | allocs/op |
|---|---|---|---|---|---|---|---|
| Create | 120 µs | 108 µs | 283 µs | 1.49 ms | 2.56 ms † | 8.4 KiB | 165 |
| Get (default fields) | 373 ns | 271 ns | 902 ns | 271 ns | 876 ns | 462 B | 4 |
| Query (`status=todo&label=area:api`) | 27.7 µs | 17.4 µs | 160 µs | 17.3 µs | 160 µs | 80.6 KiB | 227 |
| Update (title) | 145 µs | 116 µs | 375 µs | 1.48 ms | 2.80 ms † | 6.1 KiB | 125 |
| ClaimNext | 50.9 µs | 44.5 µs | 180 µs | 1.03 ms | 1.73 ms | 40.7 KiB | 148 |
| Complete | 40.0 µs | 36.4 µs | 92 µs | 1.03 ms | 1.65 ms † | 6.1 KiB | 121 |
| HTTPGet | 47.9 µs | 39.6 µs | 162 µs | 41.8 µs | 182 µs | 8.8 KiB | 99 |
| HTTPClaimNext | 151 µs | 134 µs | 415 µs | 1.24 ms | 1.97 ms † | 55.8 KiB | 261 |

**Targets** (Brendan, 2026-12-09): the design target is server p99 under
5 ms and same-region round trip p99 under 8 ms (§8); the public claim is
server p99 under 3 ms. They were 2 ms and 5 ms. Every median here is
inside 3 ms. † marks ops where single on-disk runs went over 2 ms:
Create and Update in 10 of 10 (max 2.77 ms and 3.30 ms), HTTPClaimNext in
2 (max 2.11 ms), Complete in 1 (max 2.33 ms); ClaimNext peaked at
1.97 ms. A plain comment add (`CommentAdd/plain`, see below) is 2.84 ms
p99 on disk. Against the previous baseline (2026-11-13, `5972268`), Create
and Update are 60–80% slower in memory and ~0.5 ms slower at p50 on disk,
while reads, ClaimNext and Complete moved by at most 12%. The likely cause
is the search index that text writes now maintain (T-63, T-44, T-71 landed
in between); not bisected. Reads, and the CPU work of writes, are well
inside the target. On disk, a write that changes no text costs about
1 ms more than in memory, which is the fsync; one that changes title or
body costs ~1.4 ms more; reads are unchanged. Under concurrent load the
group commit shares that fsync across writers (see "Measured" above for
`qtload`). The HTTP pair is about 40 µs (get) and 90 µs (claim) above the
in-process number: routing, auth, JSON encode/decode and loopback. To
compare a change, run the same `make
bench` on the base commit and on the branch, each with `-count=10` into its
own file, and diff them with the pinned benchstat:
`go run golang.org/x/perf/cmd/benchstat@v0.0.0-20260813145340-fd4a688df892 old.txt new.txt`.
benchstat is pinned so every comparison uses the same tool as this
baseline. It is never a go.mod dependency.

**Search and comments (T-63).** `BenchmarkSearch` seeds its own
workspace, 20k tickets with 60k comments (3 per ticket, 150–400 bytes of
made-up Zipf-distributed words), with words planted at known rates. It
runs four `q=` searches through the service layer and reports the hit
count, so a comparison shows both sides found the same tickets.
`BenchmarkCommentAdd` adds a ~2 KB comment to a ticket that already has
50 comments of ~2 KB, and to a plain ticket, on the standard 5,000-ticket
seed. An untimed delete keeps the thread at 50, and every 256 iterations
the untimed step also truncates the WAL: back-to-back writes never give
the checkpoint loop the idle second it waits for, and the WAL otherwise
grew ~140 KB per iteration until a run filled the tmpfs quota.

Taken 2026-11-14 on the same machine (Ryzen 7 7840HS, NVMe, Go 1.25.0),
`-count=10`, pinned benchstat medians, before (`bd1767c`: comments in
0005's separate `comments_fts`) and after (`7853e89`: one row per
ticket). In memory used `TMPDIR=/dev/shm` (tmpfs; `/tmp`'s per-user quota
was full), and on disk used the home filesystem. Load average was 1.7–2.7
at the start of each pass, rising to 3.4–4.1 by the end of the last
(on-disk, after) pass. Every change shown is significant (p=0.000).
Hits are identical before and after.

| Benchmark | hits | p50 mem before → after | p99 mem before → after | p50 disk before → after | p99 disk before → after |
|---|---|---|---|---|---|
| Search `sess* expi*` (two-word prefix) | 1,883 | 9.95 → 1.10 ms | 12.2 → 1.66 ms | 9.80 → 1.57 ms | 10.7 → 1.94 ms |
| Search `ser*` (broad prefix) | 8,478 | 6.94 → 2.22 ms | 9.02 → 3.06 ms | 6.72 → 2.51 ms | 7.70 → 3.49 ms |
| Search `narwhal` (only in comments) | 296 | 198 → 107 µs | 505 → 329 µs | 192 → 115 µs | 486 → 349 µs |
| Search `session expi*` (word + prefix) | 1,883 | 9.98 → 1.00 ms | 11.9 → 1.64 ms | 9.82 → 1.50 ms | 10.5 → 2.00 ms |
| CommentAdd, 50 × 2 KB thread | — | 121 µs → 1.29 ms | 211 µs → 2.09 ms | 893 µs → 2.87 ms | 1.64 → 4.81 ms |
| CommentAdd, no comments | — | 121 → 151 µs | 215 → 316 µs | 885 µs → 1.06 ms | 1.56 → 1.93 ms |

Search is faster at p50 and p99 in every case: 5–10× for the
multi-word queries, 2.2–3.1× for the broad prefix and 1.4–1.9× for the
comment-only word (the larger factor at p50 in memory, the smaller at
p99 on disk). Comment add now re-tokenizes the
ticket's whole thread (~11 µs per KB), which Brendan accepted on
2026-11-14 (§12 row 9). Allocations are unchanged.

**Prefixes past the stem (T-44).** `BenchmarkSearch` gained three cases on
the same seed: `rare-plus-broad` (`narwhal ser*`), `finished-word-prefix`
(`connections*`, which must still find "connected") and `mid-word-prefix`
(`searchi*`, a half-typed word past its stem `search`), with
`search…`/`connect…` words planted from their own random source so the
older cases' text and hits are unchanged. A `size` case reports the
database's live bytes and its full-text tables' bytes. Taken 2026-11-14,
same machine, `-count=10`, pinned benchstat medians, before (`2c8fb61`)
and after (`00cecbc`: migration 0007's `search_words` and prefix
expansion), the passes interleaved (before/after in memory, then
before/after on disk) so machine drift lands on both sides. In memory
used `TMPDIR=/dev/shm`, on disk the home filesystem. Load average rose
from 1.5 to 4.4 across the four passes. Changes are significant
(p<0.05) except where marked ~. The deltas are absolute.

| Benchmark | hits before → after | p50 mem | p99 mem | p50 disk | p99 disk |
|---|---|---|---|---|---|
| Search `sess* expi*` (two-word prefix) | 1,883 → 1,883 | 1.46 → 1.88 ms (+0.41) | 1.94 → 2.37 ms (+0.43) | 1.45 → 1.84 ms (+0.40) | 1.93 → 2.40 ms (+0.46) |
| Search `ser*` (broad prefix) | 8,478 → 8,478 | 2.49 → 2.76 ms (+0.27) | 3.37 → 3.59 ms (+0.22) | 2.41 → 2.70 ms (+0.29) | 3.38 → 3.52 ms (+0.14) |
| Search `narwhal ser*` (rare + broad) | 109 → 109 | 0.86 → 1.14 ms (+0.28) | 1.04 → 1.38 ms (+0.35) | 0.89 → 1.16 ms (+0.27) | 1.13 → 1.38 ms (+0.25) |
| Search `session expi*` (word + prefix) | 1,883 → 1,883 | 1.39 → 1.64 ms (+0.25) | 1.94 → 2.13 ms (+0.19) | 1.37 → 1.61 ms (+0.24) | 1.93 → 2.02 ms ~ |
| Search `narwhal` (whole word) | 296 → 296 | 115 → 126 µs | 357 → 362 µs ~ | 120 → 122 µs | 368 → 357 µs |
| Search `connections*` (finished word) | 2,196 → 2,196 | 0.62 → 0.73 ms (+0.11) | 1.19 → 1.28 ms (+0.09) | 0.60 → 0.70 ms (+0.09) | 1.11 → 1.21 ms (+0.11) |
| Search `searchi*` (past the stem) | **0 → 1,162** | 25 → 491 µs | 70 → 902 µs | 33 → 467 µs | 85 → 843 µs |
| CommentAdd, 50 × 2 KB thread | — | 1.29 → 1.34 ms (+0.05) | 2.07 → 2.17 ms ~ | 2.93 → 3.05 ms ~ | 4.80 → 4.81 ms ~ |
| CommentAdd, no comments | — | 153 → 214 µs (+0.06) | 323 → 465 µs (+0.14) | 1.31 → 1.10 ms (−0.22) | 2.10 → 1.98 ms (−0.12) |

Database bytes (pages in use) at the 20k / 60k seed: 68.2 → 73.0 MB
(+7%), of which the full-text tables are 11.4 → 15.2 MB (+33%). A search
with a prefix term pays for the vocabulary range scan and the stemming,
about 0.1–0.25 ms per prefix term, not for extra postings: a prefix still
inside its stem adds no OR terms. `searchi*` now finds 1,162 tickets
(the stem family of "searching": also "search" and "searched") instead
of none. A comment add tokenizes only the new comment once more, so the
long thread is unchanged within noise. Allocations rise only for
prefix searches (the word list and the stemming).

**Relevance and the any-word fallback (T-71).** `BenchmarkSearch`'s web-box
cases now send what the box does (`order=n&match=all`); three agent-shaped
cases use the defaults. Before is `582be2b`, the benchmark change alone; after
is T-71. `benchstat`, `-count=10`, mean per op:

| Case | Before | After |
|---|---|---|
| Web box: `sess* expi*`, `ser*`, `session expi*`, `narwhal ser*`, `searchi*`, `connections*` | | unchanged within noise (−9% to +2%) |
| `narwhal` (296 hits, now ranked) | 138 µs | 336 µs |
| `session expired server` (now ranked) | 1.07 ms | 2.03 ms |
| `session` (~3k hits, now ranked) | 1.86 ms | 6.35 ms |
| `narwhal searching connected qtevalabsent` (no ticket has all four) | 71 µs, nothing | 2.32 ms, 1,442 hits ranked |

Ranking costs about 1.5 µs per hit. A fallback is SQLite scoring every OR
match: in a CPU profile that is ~85% of it, and dropping common words is
~0.3 ms. The database grows by 0.1%; the vocabulary view stores nothing.

**Partial matches under every-word ones (T-131).** This adds a case,
`narwhal searching`: 16 tickets have both words. Before is `4be09ac` with
the new case added; after is T-131. `benchstat`, `-count=10`:

| Case | Before | After |
|---|---|---|
| `narwhal searching` | 243 µs, 16 hits | 1.08 ms (p99 1.7 ms), 26 hits: 10 partial matches appended |
| Every other case | | unchanged; the run shows −19% to 0%, which is the before run's noise (±15%) |

The extra time is SQLite scoring the OR to rank it, the same work as a
fallback; the T-131 path reads only 10 rows past the every-word hits.

### Search eval (`make eval-search`)

Benchmarks say how fast search is; the eval says whether it finds the
right ticket. The question it asks: can an agent find a ticket it only
half-remembers, and in how many calls? Like the benchmarks, it runs on
demand only, never in `make test` or CI (T-70). The pinned regressions
live as ordinary store tests.

**How it works.**
- `cmd/qteval` loads `eval/search` into a fresh workspace, in process: the
  real HTTP handler on a loopback listener, SQLite in a temp directory.
  The load is 20,360 tickets and 10,946 comments:
  - 360 realistic tickets in six projects;
  - 15,000 templated tickets that reuse those projects' vocabulary;
  - 5,000 qtsim tickets.

  Everything is loaded in one seeded order, so ids and results are
  deterministic.
- It replays 360 cases per query writer: 120 targets × 3 kinds of
  recollection (a gist, a detail that often lives only in a comment, a
  teammate's request in lay terms).
- The queries were written blind, by agents that saw only the recollection
  and the tool description; there are Sonnet and Haiku writer sets.
  `eval/search/README.md` describes how the data was made.
- Each query is replayed as:
  - an agent sends it: raw text, page 1 of 50, in the default order;
  - the web box sends it: `word*` on every word, the final text.

  The first search is also typed into the box, one keystroke at a time.
- It also scores what-if policies straight from `tickets_fts`: BM25 order,
  and an OR fallback.
- The report shows deltas against `eval/search/baseline.json`
  (`EVALFLAGS=-update` records a new one), plus the cases newly found or
  lost. Latency is printed but never treated as a regression. A run takes
  about a minute.

**Before T-71 (main at 892aad8, T-44).**

| | haiku | sonnet |
|---|---|---|
| First search finds it (page 1) | 46% | 39% |
| Within 3 searches | 74% | 64% |
| First search returns zero hits | 48% | 60% |
| What-if: AND + BM25, OR + BM25 when AND finds nothing, first search top 5 | 74% | 89% |
| What-if: the same, within 3 searches top 5 | 95% | 98% |

The spike behind it (T-70 comments) ran the same cases against older
binaries:
- **T-40/T-63** (comments in the index) found about 50 more cases within
  three searches per writer, and lost none.
- **T-44** changed no agent result. Agents essentially never type `*`: 1
  query in 2,160 did. In the search box, T-44 cut the share of typed
  first searches that blank the board at some keystroke from 69% to 52%.
  On main nearly all of those (375 of 378) blank because the whole query
  finds nothing; the other 3 blank only mid-word.

The dominant failure is AND across every word. Agents type four or five
words, so most first searches find nothing. Ranking alone doesn't help;
the OR fallback does (T-71).

**After T-71** (relevance order and the any-word fallback; §12 row 9):

| | haiku | sonnet |
|---|---|---|
| First search finds it (page 1) | 46% → **84%** | 39% → **95%** |
| Within 3 searches | 74% → **97%** | 64% → **100%** |
| First search: target in the top 5 | 41% → 73% | 38% → 89% |
| First search returns zero hits | 48% → 0% | 60% → 0% |

That matches the spike's what-if prediction within a point. No case that
was found before is lost, and the search box rows are unchanged.

**After T-131** (partial matches under fewer than 50 every-word hits; §12
row 9). The eval already had cases of the shape: in 21 haiku and 4 sonnet
first searches, the every-word hits left out the target. Stop words not
being required moved none of them, so they weren't adopted. Before, a
replay from `tickets_fts` scored the choices: appending every partial match
found 314 / 344, the best 10 found 310 / 343, and the best 5 found 307 /
342. The run matched the replay exactly:

| | haiku | sonnet |
|---|---|---|
| First search finds it (page 1) | 84% → **86%** (301 → 310) | 95% (341 → 343) |
| Within 3 searches | 97% → **98%** (349 → 351) | 100% |
| First search: target in the top 5 | 73% → 74% | 89% |
| First search: response bytes, median | 6.1 → 7.0 KB | 7.4 KB |
| First search: partial matches appended | 48% | 39% |

No query lost its target or moved it in the order (2,160 agent queries).
Searches that get partials take p50 2.0 / p99 4.8 ms, against every-word
alone at 0.7 / 1.7 ms and the any-word fallback at 3.1 / 7.0 ms. The search
box is unchanged, because it sends `match=all`.

**Using it.**
- Tune search changes on the haiku cases and judge them on sonnet, so the
  eval doesn't become the thing being optimised.
- `eval/search/briefs/agentic.md` is an optional end-to-end check, which
  `qteval` doesn't run: blind agents use the real CLI, and are graded on
  their answers and their call counts. In the spike, Sonnet agents found 34
  of 36 tickets but needed 4.3 `qt` calls each.
