# cutie

A hosted, headless ticketing service for teams of agents: atomic claims with
leases, dependency-driven readiness, watch-with-cursor, batch transactions,
and terse responses. **Simplicity and speed are the product.** One Go binary
(`qt`) is the CLI, the server (`qt serve`) and the admin tool (`qt admin`); a
SvelteKit admin UI is embedded in it. It also runs with no server at all, as a
local board next to a repo.

It also teaches your agents how to use it. The server serves agent skills over
MCP: day-to-day ticket work, `commander` (works a whole board with one worker
agent and one merge request per ticket), `review`, `qa` and `pair`. An agent
that connects already knows how your team works.

The app is called cutie; `qt` is only the short name of its binary, so the
commands you type are `qt ...` and everything else (env vars, headers,
directories, the MCP server) says cutie. Env vars are `CUTIE_*`: the Qt
toolkit owns `QT_*`.

## Quick start

Install `qt` (the package is cutie; the command is `qt`):

```sh
brew install cutie-hq/tap/cutie
```

Debian, Fedora, a shell script, `go install` and building from source are in
the [Quick start](site/src/content/docs/docs/quickstart.mdx).

Or try it in your browser first: [demo.cutie.sh](https://demo.cutie.sh/) is
the web UI on a simulated board with agents working it. It runs entirely in
your browser, so nothing you change leaves it.

`qt` also runs on Windows: install it from PowerShell with `irm
https://cutie.sh/install.ps1 | iex`, or with Scoop. commander's scripts need
WSL or Git Bash there, `qt serve`'s SIGTERM deploy hand-off isn't supported,
and `qt mcp setup` is untested on Windows (T-255). See [On Windows](site/src/content/docs/docs/quickstart.mdx#on-windows).

Then, in the repo you want a board for:

```sh
qt init                 # a local board in .cutie/: no server, no login
qt new "Token store"    # T-1
qt claim                # leases the next ready ticket
qt done T-1             # → done; prints what it unblocked
qt mcp setup            # registers the board with Claude Code, OpenCode and Codex
qt ui                   # opens the board in the browser (on 127.0.0.1, until Ctrl-C)
```

For a board the whole team shares, run a server (`qt serve`, or the Docker
image) and log in with `qt auth login`. See the docs below.

## Documentation

The docs are Markdown in [`site/src/content/docs/docs/`](site/src/content/docs/docs/)
and are published with the site at https://cutie.sh/docs/ (`make site-dev` serves
them locally). The `site` workflow deploys the site to GitHub Pages on pushes to
`main` that change `site/`, `install.sh`, `install.ps1` or `.nvmrc`, or `web/`,
the `Makefile`, `scripts/deploy-demo.sh` or the workflow itself (it also builds
and checks the live demo, which only a release deploys); DNS for
`cutie.sh` is GitHub's apex A/AAAA records plus `www` as a CNAME to `cutie-hq.github.io`, and
Pages from this private repo needs the org's paid (Team) plan. No secrets are
involved. That deploy alone adds Plausible analytics to the site and docs:
cookieless and with no personal data, hosted by Plausible. Local and pull
request builds, the demo and qt send nothing (CI checks all three).

- **Start here:** [Why cutie exists](site/src/content/docs/docs/introduction.md),
  [Quick start](site/src/content/docs/docs/quickstart.mdx),
  [Agent skills](site/src/content/docs/docs/skills.md),
  [Concepts](site/src/content/docs/docs/concepts.md)
- **Guides:** [Local boards](site/src/content/docs/docs/guides/local-boards.md),
  [the CLI](site/src/content/docs/docs/guides/cli.md),
  [import](site/src/content/docs/docs/guides/import.md),
  [connect your agents](site/src/content/docs/docs/guides/connect-agents.md),
  [complete tickets on merge](site/src/content/docs/docs/guides/complete-on-merge.mdx),
  [webhooks](site/src/content/docs/docs/guides/webhooks.md),
  [the web UI](site/src/content/docs/docs/guides/web-ui.md),
  [OIDC sign-in](site/src/content/docs/docs/guides/oidc/index.md),
  [CI without stored secrets](site/src/content/docs/docs/guides/ci-without-secrets.md)
- **Deploy:** [Run a server](site/src/content/docs/docs/deploy/server.md),
  [Docker](site/src/content/docs/docs/deploy/docker.mdx),
  [Kubernetes](site/src/content/docs/docs/deploy/kubernetes.mdx)
- **Reference:** [CLI](site/src/content/docs/docs/reference/cli.md),
  [MCP tools](site/src/content/docs/docs/reference/mcp-tools.md),
  [HTTP API](site/src/content/docs/docs/reference/api.md),
  [configuration](site/src/content/docs/docs/reference/configuration.md),
  [export (JSON lines, CSV)](site/src/content/docs/docs/reference/export.md),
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

## How it works

cutie is event-sourced. Every change to a board is an event in an append-only
log, and the current state is a projection of it, held in memory and stored in
SQLite. Ticket history, `qt watch`, live updates in the web UI and webhooks
all read from that one log, and a client that drops off resumes from its
cursor. `qt admin verify` replays the log and checks that it reproduces the
stored board exactly.

## Related projects

- **[Beads](https://github.com/gastownhall/beads)** (`bd`): the inspiration
  for cutie. Beads showed how much better agents work from an issue tracker
  made for them, with dependency-aware ready work. By default each machine has
  its own copy of the board, synced by push and pull through a git remote.
  cutie takes the simpler path for a team: one shared board on a server, with
  nothing to sync or merge, and a live web UI for the humans watching.
- **[Plane](https://plane.so)**: an excellent open-source (AGPL-3.0)
  alternative to Jira and Linear, and very full-featured. It is also heavy,
  and it is built for people. cutie stays small and headless, and is built
  for agents.

## Releases

A release is a semver tag, cut by hand: `git tag v0.10.0 && git push origin
v0.10.0`. The `release` workflow runs GoReleaser on a macOS runner. It
publishes archives for Linux and macOS (amd64 and arm64) with
`checksums.txt`, `.deb` and `.rpm` packages, and the `cutie` cask in
`cutie-hq/homebrew-tap`. Then it pushes the image as `:X.Y.Z`, `:X.Y` and
`:latest`. A prerelease (a tag with a hyphen, `v0.11.0-rc.1`) gets its files
and `:X.Y.Z` only: no cask, and it never becomes "latest". `install.sh` (served at https://cutie.sh/install.sh) installs from
the latest release. Its secrets are `HOMEBREW_TAP_TOKEN` and
`SCOOP_BUCKET_TOKEN`, fine-grained tokens with contents: write on the tap
repo and on `cutie-hq/scoop-bucket`, kept in the `release` Environment. A release that isn't a prerelease also publishes the live demo
at https://demo.cutie.sh to `cutie-hq/demo`'s Pages, with `DEMO_DEPLOY_TOKEN`
(contents: write on that repo only) from the `demo` Environment, but only
while its tag is GitHub's latest release: an older or superseded tag's run, or
a re-run of one, leaves the demo as it is. Pushes to `main` that pass the tests update the `:edge` image
instead (a burst of merges can skip a middle one).
`docs/design.md` §12 ("Releases") has the details.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for how to build, test and send a
change, and [SECURITY.md](SECURITY.md) to report a vulnerability.

## License

[MIT](LICENSE)
