# cutie

A hosted, headless ticketing service for teams of agents: atomic claims with
leases, dependency-driven readiness, watch-with-cursor, batch transactions,
and terse responses. **Simplicity and speed are the product.** One Go binary
(`qt`) is the CLI, the server (`qt serve`) and the admin tool (`qt admin`); a
SvelteKit admin UI is embedded in it. It also runs with no server at all, as a
local board next to a repo.

The app is called cutie; `qt` is only the short name of its binary, so the
commands you type are `qt ...` and everything else (env vars, headers,
directories, the MCP server) says cutie. Env vars are `CUTIE_*`: the Qt
toolkit owns `QT_*`.

## Quick start

Build `qt` (Go 1.26+ and a C compiler; packages are coming):

```sh
make build              # bin/qt
export PATH="$PWD/bin:$PATH"
```

Then, in the repo you want a board for:

```sh
qt init                 # a local board in .cutie/: no server, no login
qt new "Token store"    # T-1
qt claim                # leases the next ready ticket
qt done T-1             # → done; prints what it unblocked
qt mcp setup            # registers the board with Claude Code, OpenCode and Codex
```

For a board the whole team shares, run a server (`qt serve`, or the Docker
image) and log in with `qt auth login`. See the docs below.

## Documentation

The docs are Markdown in [`site/src/content/docs/docs/`](site/src/content/docs/docs/)
and are published with the site (`make site-dev` serves them locally).

- **Start here:** [Why cutie exists](site/src/content/docs/docs/introduction.md),
  [Quick start](site/src/content/docs/docs/quickstart.md),
  [Concepts](site/src/content/docs/docs/concepts.md)
- **Guides:** [Local boards](site/src/content/docs/docs/guides/local-boards.md),
  [the CLI](site/src/content/docs/docs/guides/cli.md),
  [connect your agents](site/src/content/docs/docs/guides/connect-agents.md),
  [agent skills](site/src/content/docs/docs/guides/skills.md),
  [complete tickets on merge](site/src/content/docs/docs/guides/complete-on-merge.md),
  [webhooks](site/src/content/docs/docs/guides/webhooks.md),
  [the web UI](site/src/content/docs/docs/guides/web-ui.md),
  [OIDC sign-in](site/src/content/docs/docs/guides/oidc.md),
  [CI without stored secrets](site/src/content/docs/docs/guides/ci-without-secrets.md)
- **Deploy:** [Run a server](site/src/content/docs/docs/deploy/server.md),
  [Docker](site/src/content/docs/docs/deploy/docker.md),
  [Kubernetes](site/src/content/docs/docs/deploy/kubernetes.md),
  [AWS](site/src/content/docs/docs/deploy/aws.md)
- **Reference:** [CLI](site/src/content/docs/docs/reference/cli.md),
  [MCP tools](site/src/content/docs/docs/reference/mcp-tools.md),
  [HTTP API](site/src/content/docs/docs/reference/api.md),
  [configuration](site/src/content/docs/docs/reference/configuration.md),
  [troubleshooting](site/src/content/docs/docs/troubleshooting.md)
- **Design:** [`docs/design.md`](docs/design.md), the full design and every
  decision made during the build-out.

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

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for how to build, test and send a
change, and [SECURITY.md](SECURITY.md) to report a vulnerability.

## License

[MIT](LICENSE)
