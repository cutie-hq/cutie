# Adding a harness

A harness is an agent CLI that cutie's skills run in: Claude Code,
OpenCode and Codex so far. This is the maintainer's procedure for adding
one, end to end: `qt mcp setup` configures it, its agents read the board's
skills, commander drives it as a worker and runs as it, and a live QA run
proves it. It is not a shipped skill: shipped skills stay repo-agnostic and
harness-neutral.

## The rule: a new harness is new adapters

Supporting a harness adds files beside the existing ones. It never edits
the workflow:

- an `internal/mcpsetup/<client>.go` adapter;
- a `skills/commander/agents/<kind>.md` agent adapter;
- the backend's patterns for its screen (`herdr-phase-done.sh`), where its
  gates or busy states differ.

`skills/commander/SKILL.md` stays as it is. Its default model rows get no
entry for the new harness: the agent adapter carries defaults for when the
team rules have none, and teams set their own in `CUTIE.md`. If
something truly can't go in an adapter, it gets a harness-neutral change
to SKILL.md, raised at the plan gate. Wording that lists harnesses ("claude
and opencode") is itself such a gap: make it neutral rather than add a
name.

## Probing a harness

Learn the facts from the real CLI, cheaply, before writing anything:

- **Isolate it.** Give it a throwaway home (Codex: `CODEX_HOME`; Claude:
  `CLAUDE_CONFIG_DIR`; OpenCode: `HOME`/`XDG_*`, plus its own service port)
  and a scratch git repo, in a temp dir. Never write a user-level config.
  Never print a file that may hold credentials (auth files, user configs
  with keys).
- **Use the cheapest model at low effort** for anything that runs a turn,
  and prefer probes that need none: `--help`, feature lists, `mcp
  list`/`get`, and the TUI's footer after a slash command.
- **Drive the TUI under the backend** (Herdr: a tab in your own workspace,
  `herdr agent start <name> --kind <kind>`) to read its screens: footer,
  busy line, gates, and the status Herdr reports at each one. Stop it the
  way its adapter will, and close the tab.
- Record what each probe showed (version, command, result) in the ticket
  and in `docs/design.md`.

## Touch points

### 1. `qt mcp setup` adapter (`internal/mcpsetup`)

One file implementing `adapter`, one entry in `clients`, the command's help
text, and `<client>_test.go` on a fake client in `mcpsetuptest` (see
design.md, *One-command MCP setup*). Probe:

- **Its MCP CLI:** add, remove and get (or list), and whether add replaces
  an existing entry in place. Writes go through the client's own CLI. Read
  an old entry from its file when it is JSON, else through its own `get`.
- **Scopes:** user, project and private per-repo. Where each file lives.
  Which wins when both have `cutie`.
- **Worktrees:** does a repo's entry reach a linked worktree (committed?
  untracked?), and does the harness need the project trusted first?
- **The MCP server's environment and cwd:** run a wrapper that dumps `env`
  and `pwd`, then execs `qt mcp`. Anything `qt mcp` needs that the
  harness drops (`CUTIE_*`, `XDG_CONFIG_HOME`) gets a note from setup.
- **One real call** through the entry setup wrote (e.g. `describe_workspace`).

### 2. Skills loading

Does it load MCP-served skills (SEP-2640) natively, behind a flag, or not
at all? If not, can it read an MCP resource (`skill://skill/SKILL.md`)?
That decides how the agent adapter briefs a stage skill. Update the
the docs' *Where they load* (`site/src/content/docs/docs/skills.md`).

### 3. Commander's agent adapter (`skills/commander/agents/<kind>.md`)

Copy the shape of an existing adapter. The capability checklist, each item
probed:

| Capability | Find out |
|---|---|
| Kind | the backend's name for it (`herdr agent start --kind`) |
| Instruction file | which file it reads (AGENTS.md, CLAUDE.md), and whether it falls back to the other |
| Stage skills | native skills, or resources to read (§2) |
| Model and effort | launch flags for both; where the screen shows them, to verify before the brief |
| Models | defaults for when the team rules have no value for this kind |
| Plan mode | launch flag or in-session command; does entering it change model or effort (a trap)? |
| Plan gate | what it looks like, the status the backend reports for it, the keys to approve, approve with changes and leave plan mode, and the options to avoid |
| Question form | the tool; blocking or not, in each mode; the status it reports; keys; where free text goes |
| Auto mode | the flag for review and QA, and for building after the plan |
| Permission prompts | when they appear under that mode |
| Own session id | an environment variable in its shell |
| A worker's session id | the backend's listing, or where else |
| Fork | the command that opens a copy of a session with model and effort applied (the liaison) |
| Resume | the command that reopens a lost worker's session |
| Waiting | can it run `watch.sh` as a background job that wakes it, or must it poll, and at what cost? Does it cap a job's lifetime, and how long does its prompt cache live? |
| Stop | how it exits cleanly |
| Worktree trust | does a new worktree prompt before it works? |

### 4. Backend patterns (`skills/commander/backends/`)

Where the backend's status misreads the harness, the watcher's patterns
cover it (`herdr-phase-done.sh`):

- `gate_re`: gate text that Herdr reports as `done` or `idle`;
- the busy marker (`esc to interrupt`);
- the running-shell marker in the footer (`N shells`, `N monitors`,
  `N background tasks`, `N background terminals`).

Then regenerate `scripts.sha256` (in `skills/commander`, every `*.sh` through
`sha256sum`, the lines sorted), and add a case to the watcher tests in
`internal/mcp/commander_scripts_test.go`. The fake Herdr there serves a
screen from a file. The backend's own doc (`backends/herdr.md`) changes only
if a step works differently.

The Orca backend (`orca-phase-done.sh`) reads the state Orca's hooks report.
Check that Orca knows the new harness (`agentIdentity` in `orca terminal show`),
that each gate reads as `waiting` or carries an `agentWait` (Codex's don't: see
`CODEX_GATE`), that a background job shows in its state or its footer, that two
workers at once each get their own state (OpenCode's shared server broke that),
and where a plan longer than the screen can be read whole (`whole_reply`).

The Claude Desktop backend (`claude-desktop-phase-done.sh`) reads a Claude
Code transcript instead of a screen, and runs only Claude Code workers. A
new harness doesn't touch it. If Claude Code's transcript entries change,
update its parser and the fixtures in
`internal/mcp/commander_desktop_test.go`.

### 5. Setup skill (`skills/setup/SKILL.md`)

Model defaults it proposes under the new harness, keyed by its kind.

### 6. Docs and design.md

- Docs: the setup scope table (`guides/connect-agents.md`), *Where they load* and the commander row (`skills.md`), under `site/src/content/docs/docs/`.
- design.md: *One-command MCP setup* (the probed facts), plus a §12
  entry when a decision was made.

### 7. Real-client tests (`make test-clients`)

Every harness is covered here; this step is never optional. Add a
`realClient` in `cmd/qt/mcpclients_test.go`: its key and model variables,
a sandboxed environment, and one non-interactive run limited to the cutie
tools. Add a pinned install to the CI job `test-clients` in
`.gitlab-ci.yml` (`latest` on the schedule), and an install of the latest
release to `.github/workflows/test-clients.yml`, the weekly GitHub run,
which pins nothing. Model ids and provider key names live only in CI
variables.

The harness isn't done until its case has passed once for real:

- Name the CI variables it needs (a provider key, a model) in the plan.
  The human creates them: a key and its cost are theirs to give, and
  agents never handle the key's value.
- Its first green run is the CI `test-clients` job on the harness's merge
  request (it runs there whenever `internal/mcpsetup` changes), or a local
  `make test-clients ENV_FILE=...` the human runs. GitHub runs the suite
  only on `main`, weekly or dispatched by hand (never on pull requests), so
  a GitHub run comes only after the merge: don't rely on it for a new
  harness's first green run. A case still skipped for missing variables
  isn't a pass.

### 8. Live QA

The proof is a live commander run, all on the new harness, on the
simple-crm test bed:

- `/cutie:commander auto`, commander and workers both on it;
- the same three unflagged tickets as T-154's QA:
  - merge same-named companies (parks);
  - daily SMS reminders (parks);
  - copy-phone button (control).

It passes T-154's checklist:

- it parks at intake;
- it decides routine plans itself under auto;
- it never blocks its own session on a form;
- the liaison runs the wizard, then `Decision (by <human>)`, then messages
  the commander;
- `hitl` is dropped, and the ticket restarts with "Decided before work
  began (comment N)".

It also passes the harness's own checks: the model and effort hold in
plan mode, the plan gate is caught as a gate, and the fork works. Run
setup at both scopes as part of it. The human runs this QA; the
implementer doesn't.
