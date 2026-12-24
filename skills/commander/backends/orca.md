# commander backend: Orca

Implements commander's backend operations with [Orca](https://orca.dev),
an app that runs coding agents in terminals, one workspace per git worktree.

**Preconditions:** this session runs in an Orca terminal
(`ORCA_TERMINAL_HANDLE` is set), `orca status` says `runtimeReachable: true`,
and `orca` and `python3` are on the `PATH`. This is how commander detects Orca.
**The installed CLI is the authority on syntax**: run `orca skills get orca-cli`
once per session and read it. This file covers what that doesn't: the traps met
when one agent session drives others.

**You run on OpenCode:** check that `$ORCA_TERMINAL_HANDLE` is your own terminal
(its screen, read as in *gate*, shows this session). If it isn't, you are on
OpenCode's shared server, which has the variables of whichever terminal started
it: ask the human to restart you with `opencode --standalone --session <your
session id>`.

**Don't use `orca orchestration`** (Runs, Tasks, `worker-start`,
`worker_done`), even if an Orca skill suggests it for supervising agents. The
board already holds that state: a worker would get a second set of
instructions on how to report, and commander would wait on the wrong one.

## The operations

| Operation | Orca |
|---|---|
| workspace | `orca worktree create`, then put the branch right (below) |
| start | `orca terminal create --command '<kind> <the adapter's launch args>'`, then `orca terminal rename` |
| send | `orca terminal send --text … --enter` |
| watch | `orca-phase-done.sh` beside this file, run for you by commander's `watch.sh` from the local copy of its scripts (`$CUTIE_SCRIPTS/backends/`) |
| gate | `orca terminal read --screen`, then `orca terminal send` with the key |
| stop | the adapter's exit, then `orca terminal close --tab` |
| list | `orca terminal list --json` (title, `agentIdentity`, `worktreePath`) |
| teardown | detach the worktree's HEAD, then `orca worktree rm` |
| open, notify | a terminal in your own workspace; the workspace's comment (*Park and liaison*) |

**Names and handles.** Every terminal command takes a handle (`term_…`). Orca
issues new handles when it restarts; a `terminal_handle_stale` error means
look it up again. The agent's name is the terminal's title, and that is how
the watcher and you find a worker:

```bash
orca terminal list --limit 1000 --json | python3 -c "
import json, sys
for t in json.load(sys.stdin)['result']['terminals']:
    if t['title'] == sys.argv[1] and t.get('agentIdentity'): print(t['handle'], t['worktreePath'])" impl-t12
```

## workspace

The repo must be one Orca knows: `orca repo list` shows the main checkout. If
not, `orca repo add --path <main checkout>` and tell the human you added it.
Orca can't see a worktree made with plain `git worktree add`, so always create
it here:

```bash
git fetch origin --prune
root=$(dirname "$(git rev-parse --path-format=absolute --git-common-dir)")   # the main checkout, even from a worktree
orca worktree create --repo "path:$root" --name t-12-slug --base-branch origin/<default branch> --setup skip --json
# .result.worktree.path → the worktree path; use it, never guess one
made=$(git -C <path> branch --show-current)
```

`--setup skip`, because *Worktree setup* (the team rule) is what prepares it.
**Orca chooses the branch name**, so check `$made` every time:

- **A new branch** may get a prefix from the person's Orca settings
  (`jane/t-12-slug`), which `qt` can't read a ticket from. If `$made` isn't
  `t-12-slug`: `git -C <path> branch -m t-12-slug`.
- **An existing branch** is never checked out: Orca makes `t-12-slug-2` from the
  base instead, without an error. Switch to the real one and drop the extra:
  `git -C <path> switch t-12-slug && git -C <path> branch -D "$made"`. Then read
  `git -C <path> log --oneline -1` before dispatching. The switch is refused while
  another worktree has the branch (`git worktree list`), for example one made
  outside Orca: once that one is clean and nothing runs in it, free the
  branch with `git -C <that path> switch --detach`.

The new workspace has one plain shell terminal. Leave it; teardown closes it.

## start

```bash
cmd=$(cat <<'EOF'
<kind> <the adapter's launch args>
EOF
)
orca terminal create --worktree "path:<path>" --title impl-t12 --command "$cmd" --json
# .result.terminal.handle → <handle>
orca terminal rename --terminal <handle> --title impl-t12 --json
```

- `<kind>` is the worker's agent. Its adapter, `../agents/<kind>.md`, gives the
  launch args (what it puts "after the backend's `--`"), any steps before
  the start and checks after it. `--command` is typed into a shell, so the
  args keep their own quotes: hence the quoted heredoc.
- **Always rename, right after creating.** The `--title` alone is replaced by
  whatever title the agent sets; a renamed one stays. The watcher finds the
  worker by it.
- `create` may warn that it "could not make it discoverable". The terminal is
  running; carry on, as long as `orca terminal show` says `orphaned: false`. If it
  says `true`, run `orca terminal focus --terminal <handle>` first: Orca reports no
  agent state for a terminal without a tab.
- **Verify before the brief**, once `orca terminal show --terminal <handle> --json`
  has an `agentIdentity`: it is the `<kind>`, `worktreePath` is the ticket's
  worktree, and `agentWait` is `null`. Then read the screen (*gate*): the input
  box is showing, with the mode, model and effort the adapter says.
- **A startup prompt covers the input box**, and a brief sent to it is lost or
  answers it. `agentWait.reason` names most of them, and the screen shows the
  rest. `agent-trust-workspace` (a repo this agent hasn't run in) is the
  human's to answer. `agent-update-prompt`: choose to skip, never update. An
  offer of a new feature: `esc`.
- **OpenCode workers: add `--standalone` to the launch args.** Without it every
  OpenCode on the machine shares one server, and Orca credits all their states
  to the terminal that started it: one worker's question shows up as another's.
  The session is still made and switched with `opencode api`, as the adapter
  says, but the screen keeps saying `Plan` until the worker's next turn after a
  switch to `build`: check the switch with the API.
- Agent names are `<stage>-<id>`, the id lowercased without its dash
  (`impl-t12`, `rev-crm3`), unique among live agents.

## send

1. Write the brief through a **quoted** heredoc to a temp file (`mktemp`), never
   an inline double-quoted string. Briefs are full of backticks, and an unquoted
   heredoc runs them in your shell.
2. `orca terminal send --terminal <handle> --text "$(cat "$brief")" --enter --wait-submit 10 --json`.
   Multi-line text arrives as one prompt.
3. Then, in a **separate** call, re-arm commander's `watch.sh` with this
   worker as a `--worker`.

`accepted: true` with the stage `turn_started` means it is working. Claude Code
reports that stage; for other agents the receipt stops at `input_accepted`,
which isn't a failure: look at the screen. **Never send a brief twice** because a
receipt was short.

Phrase briefs plainly. Wording like "you have standing approval to proceed without
anyone" reads as creating an unsupervised agent and gets refused.

## watch

```bash
CUTIE_SCRIPTS="${XDG_DATA_HOME:-$HOME/.local/share}/cutie/commander"
bash "$CUTIE_SCRIPTS/backends/orca-phase-done.sh" <agent> --worktree <path> --base <START> --max <S>
```

commander's `watch.sh` runs one per `--worker` and prefixes its line with
`WORKER <agent>`; run it directly only in the no-`qt`-CLI fallback, with
`--max 840` so you wake to heartbeat. It samples every 5 s. Orca installs hooks
in each agent, so its state (working, waiting, done) is reported by the
agent rather than guessed from the screen. Being at rest is never a completion:
a stage reports by its outcome comment on the board, which `watch.sh` wakes on.

| Outcome | Meaning | Do |
|---|---|---|
| IDLE | done for 20 s (`--quiet`) with no background job; prints the commits since base and the last reply. Or `working` with no output for 2 minutes (`--stall`): a turn that died on an API error stays `working` in Orca | read the reply (SKILL.md, *Waiting*): a plan or question in a plain reply, a stop without an outcome comment, or a wait. `NOT THE WHOLE REPLY` under it: do what it says before you judge a plan. After an error: "Carry on" once it has passed |
| BLOCKED | a gate on 2 samples; names the tool (`ExitPlanMode`, `AskUserQuestion`), Orca's reason, `plan menu` or `a queued question` (Codex), and prints the screen, after the whole plan at a Codex plan menu | **gate** |
| IDLE-WITH-SHELL | the turn ended 10 minutes ago with a background job still running | read the reply: a kept server or a long job (re-arm) |
| TIMEOUT | still working after `--max` seconds (never with `--max 0`) | re-arm |
| GONE | no terminal has that title, or its agent has exited | find out why. A live worker under another title: rename it back |
| RESUMED | `--parked` only: seen at rest, then working on 2 samples | SKILL.md, *On `RESUMED`* |
| ERROR | Orca couldn't be read for 5 samples, or two live agents have that name | check `orca status`, or close the stray one; then re-arm |

## gate

- Read it: `orca terminal read --terminal <handle> --screen --json`
  (`.result.terminal.tail`, a list of lines). Without `--screen` a TUI comes back
  as overlapping fragments.
- **Check and act in one call**, so your key follows the read by a moment, not by
  the seconds a turn takes. That narrows the race with anyone else answering the
  gate; it doesn't close it:

  ```bash
  orca terminal read --terminal <handle> --screen --json | grep -q '<expected text>' &&
    orca terminal send --terminal <handle> --text 1 --json
  ```

  A gate belongs to the human or to you, never both at once. They can answer
  it in the same terminal.
- What each gate looks like, and the keys that answer it, are in the worker's
  agent adapter. Orca has no key names, so send the bytes:

  | Key | Send |
  |---|---|
  | `enter` | `--enter`, with no `--text` |
  | a digit, `1` | `--text 1` |
  | `esc` | `--text $'\x1b'` |
  | `up`, `down`, `right`, `left` | `--text $'\x1b[A'`, `$'\x1b[B'`, `$'\x1b[C'`, `$'\x1b[D'` |
  | `tab`, `shift+tab` | `--text $'\t'`, `$'\x1b[Z'` |
  | `shift+left` | `--text $'\x1b[1;2D'` |
  | `ctrl+c` | `--text $'\x03'` |

- **One key per call, then read the screen.** Most menus act on the digit at
  once: an `enter` after it goes to whatever comes next.
- **Feedback after `esc`** (approve with changes, Claude Code) can't use *send* as
  it is. Orca records the gate until the worker's next turn, so a prompt with
  `--enter` is refused (`agent_prompt_blocked`; `--retry-request` doesn't
  help). Once the screen shows the gate is closed, send the text, then the key:

  ```bash
  orca terminal send --terminal <handle> --text "$(cat "$feedback")" --json   # no --enter
  sleep 1                      # the input box now shows it, or "[Pasted text …]"
  orca terminal send --terminal <handle> --enter --json
  ```

  Re-arm `watch.sh` only after that: until then the closed gate still reads as
  `BLOCKED`.

## stop

A worker that has reported is still live: a message wakes it, and it can keep
committing on a branch that has moved on.

1. Start the next stage's worker first, and ask any follow-up questions.
2. Exit the agent as its adapter says, and confirm it's gone:
   `orca terminal show` no longer has an `agentIdentity`.
3. `orca terminal close --terminal <handle> --tab --json`. (`ptyKilled: false` in
   the reply is normal.) The workspace stays, even with no terminal left.

## Park and liaison

- **open**: a terminal in **your own** workspace (not the ticket's):

  ```bash
  orca terminal create --worktree "path:$(git rev-parse --show-toplevel)" --title hitl-t9 --json \
    --command "<your kind> <the adapter's liaison args>"
  orca terminal rename --terminal <handle> --title hitl-t9 --json
  ```

- **notify**: Orca marks a workspace whose agent is waiting for input, so the
  liaison's question form is itself the signal. Add what it is about: the
  question goes to a temp file `$body` through a quoted heredoc, as for **send**,
  then
  `orca worktree set --worktree "path:$(git rev-parse --show-toplevel)" --comment "$(cat "$body")" --json`
  (`T-9 needs you: <the question> · tab hitl-t9`). Once the
  decision is in, clear it with `--comment " "`, a space: Orca ignores an empty
  one without an error.
- **Your address**, for the liaison's first prompt: a title you pin on your own
  terminal, once per session, because a ticket can stay parked past an Orca
  restart and a handle can't:
  `orca terminal rename --terminal "$ORCA_TERMINAL_HANDLE" --title commander-<repo>-<4 random characters> --json`
  (another commander may be running in this repo). Write into the prompt that title and the lookup above (*Names and handles*).
  The liaison looks the handle up when it is ready to send, then uses
  `orca terminal send --terminal <handle> --text … --enter`.
- **A worker's session id**: Orca doesn't list one. Claude Code: choose it at
  the start by adding `--session-id <a new uuid>` to the launch args. Codex: the
  id ending the name of the newest `rollout-*.jsonl` under
  `${CODEX_HOME:-$HOME/.codex}/sessions` whose first line has the worktree as its
  `cwd`. OpenCode: its adapter says.
- **Close** the liaison's terminal as in *stop* once its agent has exited.

## teardown

Exit the workers and check `git status --short`. Then:

```bash
git -C <path> switch --detach          # or Orca may delete the branch
orca worktree rm --worktree "path:<path>" --json
git branch --list t-12-slug            # still there
```

- **Detach first.** `orca worktree rm` also deletes the branch that is checked
  out when it judges it merged. With a detached HEAD it has none to delete.
- It closes the workspace's terminals too. It refuses a worktree with
  uncommitted or untracked files; never `--force` past files you didn't
  create. Removing a worktree whose commits exist nowhere else discards work;
  ask first.
