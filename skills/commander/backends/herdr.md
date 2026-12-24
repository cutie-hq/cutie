# commander backend: Herdr

Implements commander's backend operations with [Herdr](https://herdr.dev), a
terminal workspace manager for coding agents.

**Preconditions:** this session runs inside Herdr (`HERDR_ENV` is `1`), and
`herdr` and `python3` are on the `PATH`. This is how commander detects Herdr. **The installed binary is the authority on syntax**: run
`herdr --skill` once per session and read it. This file covers what that doesn't:
the traps met when one agent session drives others.

## The operations

| Operation | Herdr |
|---|---|
| workspace | `herdr worktree create` → a linked workspace for the ticket |
| start | a new tab in that workspace, then `herdr agent start --kind <kind>` with the agent adapter's launch args |
| send | `herdr agent prompt` (no `--wait`) |
| watch | `herdr-phase-done.sh` beside this file, run for you by commander's `watch.sh` from the local copy of its scripts (`$CUTIE_SCRIPTS/backends/`) |
| gate | `herdr agent read --source visible`, then `herdr agent send-keys` |
| stop | create the next tab first, then the adapter's exit and `herdr tab close` |
| list | `herdr agent list` (name, status, cwd) |
| teardown | `herdr worktree remove`, while one tab is still open |
| open, notify | a tab in your own workspace; `herdr notification show` (*Park and liaison*) |

## workspace

```bash
git fetch origin --prune
herdr worktree create --cwd "$(git rev-parse --show-toplevel)" --branch t-12-slug \
  --base origin/<default branch> --label T-12 --no-focus
# .result.workspace.workspace_id → the ticket's workspace
# .result.root_pane.pane_id      → the first worker's pane
# .result.worktree.path          → the worktree path; use it, never guess one
```

- **A new branch** tracks `--base`, so `git status` reads "ahead N" against it:
  run `git -C <path> branch --unset-upstream` (`git push -u` sets the real one).
- **An existing branch** is checked out where it is, and `--base` is ignored. Read
  `git -C <path> log --oneline -1` before dispatching.
- One tab per stage, labelled with the stage. `worktree create` labels the root
  tab with a sequence number: rename it before the first worker
  (`herdr tab rename <tab> <stage>`); later tabs take `--label <stage>` at
  creation. Agent names are `<stage>-<id>`, the id lowercased without its dash
  (`impl-t12`, `qa-t12`, `rev-crm3`): unique among live agents, matching
  `[a-z][a-z0-9_-]{0,31}`.

## start

```bash
herdr agent start impl-t12 --kind <kind> --pane <pane> -- <the adapter's launch args>
```

- `<kind>` is the worker's agent: its adapter,
  `../agents/<kind>.md`, gives the launch args for plan or auto mode, an
  explicit model and effort, and any steps before the start and checks after
  it. Send no brief until those checks pass.
- **The agent's own flags go after `--`.** Without them the start succeeds and the
  agent comes up in its default mode, and you find out much later when it stalls on
  approvals. Check `argv` in the response.
- `agent_pane_busy` straight after creating a tab means the shell isn't ready:
  wait a few seconds and retry on the same pane.
- Confirm the agent is in `herdr agent list` **with the cwd you meant**. A worker
  started in the wrong checkout works on the wrong branch, and its output looks
  plausible.

## send

1. Write the brief through a **quoted** heredoc to a temp file (`mktemp`), never an
   inline double-quoted string. Briefs are full of backticks, and an unquoted
   heredoc runs them in your shell.
2. `herdr agent prompt <name> "$(cat "$brief")"`, **without** `--wait`.
3. Then, in a **separate** call, re-arm commander's `watch.sh` with this
   worker as a `--worker`.

Never put a blocking call last in a compound command, and never escape one with
`&`: the agent then works with nothing watching it. `agent prompt --wait` is not a
watcher either; sent to an agent mid-turn, it can hang without returning.

Phrase briefs plainly. Wording like "you have standing approval to proceed without
anyone" reads as creating an unsupervised agent and gets refused.

## watch

```bash
CUTIE_SCRIPTS="${XDG_DATA_HOME:-$HOME/.local/share}/cutie/commander"
bash "$CUTIE_SCRIPTS/backends/herdr-phase-done.sh" <agent> --worktree <path> --base <START> --max <S>
```

commander's `watch.sh` runs one per `--worker` (with `--max` past its own
clock, 45 minutes by default while a worker works; `--max 0`, no clock, only
with an explicit `--max 0` or when `watch.sh` has none: no `--worker` armed)
and prefixes its line with `WORKER <agent>`; run it directly only in the
no-`qt`-CLI fallback, with `--max 840` so you wake to heartbeat. It samples every 5 s and counts a
worker at rest when it is `done`/`idle` with no gate on screen, no running shell
(the footer's `N shells`, `N monitors`, `N background tasks` or `N background
terminals`) and an unchanged pane for 20 s (`--quiet`). Herdr reports some agents' gates as
`idle` or `done`, not `blocked` (the adapter says which), so the script also looks for
gate prompts at the bottom of the screen. Being at rest is never a completion:
a stage reports by its outcome comment on the board, which `watch.sh` wakes on.

| Outcome | Meaning | Do |
|---|---|---|
| IDLE | at rest; prints the commits since base and the report's tail | read the pane (SKILL.md, *Waiting*): a plan or question in a plain reply, a stop without an outcome comment, or a wait |
| BLOCKED | a gate on 2 samples (Herdr's `blocked`, or a gate prompt on screen) | **gate** |
| IDLE-WITH-SHELL | idle and unchanged for 10 minutes but a shell is still listed | read the pane: a kept server or a long job (re-arm) |
| TIMEOUT | still working after `--max` seconds (never with `--max 0`) | re-arm |
| GONE | the agent is not listed | find out why |
| RESUMED | `--parked` only: seen at rest, then `working` on 2 samples | SKILL.md, *On `RESUMED`* |
| ERROR | herdr's agent list couldn't be read for 5 samples | check herdr is running; fix, then re-arm |

A single `done` sample proves nothing: agents pass through `done` between turns
while a background shell runs.

With `--parked` (a parked worker, `watch.sh --parked <agent>`) being at rest or
at a gate is expected: it reports only `RESUMED`, `GONE`, `ERROR` or `TIMEOUT`.

## gate

`blocked` covers plan gates, question forms and permission prompts. Never send
keys on the status alone:

- Read it with `herdr agent read <name> --source visible` (other sources fail while
  blocked).
- **Check and act in one call**, so your key follows the read by a moment, not by the
  seconds a turn takes. That narrows the race with anyone else answering the gate; it
  doesn't close it:
  `herdr agent read <name> --source visible | grep -q '<expected text>' && herdr agent send-keys <name> enter`.
  A gate belongs to the human or to you, never both at once.
- What each gate looks like, and the keys that answer it (approve, approve with
  changes, pick options, move from plan to build), are in the worker's agent
  adapter. Send keys with `herdr agent send-keys`, and feedback with
  `herdr agent prompt`.

## stop

A worker that has reported is still live: a message wakes it, and it can keep
committing on a branch that has moved on.

1. Create the next stage's tab **first**: closing a workspace's last tab closes the
   workspace.
2. Ask any follow-up questions, then exit the agent as its adapter says, confirm
   it's gone (`herdr agent get <name>` reports agent_not_found, or the pane is
   back at a shell), and `herdr tab close <tab>`.

## Park and liaison

- **open**: a tab in **your own** workspace (not the ticket's), in your
  checkout, then the liaison with the adapter's launch args for it:

  ```bash
  herdr tab create --workspace "$HERDR_WORKSPACE_ID" --cwd "$(git rev-parse --show-toplevel)" \
    --label hitl-t9 --no-focus          # .result.root_pane.pane_id → <pane>
  herdr agent start hitl-t9 --kind <your kind> --pane <pane> -- <the adapter's liaison args>
  ```

- **notify**: write the body (`<the question> · tab hitl-t9`) to a temp file
  `$body` through a quoted heredoc, as for **send** (a question's backticks
  and quotes must not reach your shell), then
  `herdr notification show 'T-9 needs you' --body "$(cat "$body")" --sound request`.
- **Your address**, for the liaison's first prompt: the value of your
  `$HERDR_PANE_ID` (agent commands take a pane id), written into the prompt
  as it is: in the liaison's shell that variable names its own pane. The
  liaison sends to it with `herdr agent prompt`, without `--wait`.
- **A worker's session id**: its `herdr agent list` entry's
  `.agent_session.value`. Herdr doesn't report one for every agent; the
  adapter says where else to find it.
- **Close** the liaison's tab with `herdr tab close <tab>` once its agent has exited.

## teardown

Exit the workers and check `git status --short`. Then, while one tab is still
open, run:

```bash
herdr worktree remove --workspace <the ticket's workspace_id>
```

It removes the worktree and closes the workspace with its last tab. If the last
tab closes first, the workspace goes and the worktree stays on disk (finish with
`git worktree remove <path>`). Never
`--force` past files you didn't create. Removing a worktree whose commits exist
nowhere else discards work; ask first.
