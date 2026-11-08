# qt-commander: the Herdr backend

How qt-commander drives worker agents through Herdr. **The installed binary is the
authority on command syntax**: run `herdr --skill` once per session and read it.
This file covers what that doesn't: the traps met when one agent session drives
others.

## Layout

- **One worktree per ticket**, made from this repo, so each ticket gets its own
  linked workspace:
  ```bash
  git fetch origin --prune
  herdr worktree create --cwd "$(git rev-parse --show-toplevel)" --branch t-12-slug \
    --base origin/<default branch> --label T-12 --no-focus
  # .result.workspace.workspace_id → the ticket's workspace
  # .result.root_pane.pane_id      → the first worker's pane
  # .result.worktree.path          → the worktree path; use it, never guess one
  ```
- **One tab per stage** in that workspace, labelled with the stage. Agent names are
  `<stage>-t<n>` (`impl-t12`, `qa-t12`, `rev-t12`): unique among live agents,
  matching `[a-z][a-z0-9_-]{0,31}`.
- **Existing branch:** `worktree create` checks it out where it is and ignores
  `--base`. Read `git -C <path> log --oneline -1` before dispatching, and bring the
  branch up to date (fast-forward its remote, then rebase) before recording START.

## Starting a worker

```bash
herdr agent start impl-t12 --kind claude --pane <pane> -- \
  --name impl-t12 --permission-mode plan --model <model> --effort <effort>
```

- **The agent's own flags go after `--`.** Without them the start succeeds and the
  agent comes up in its default mode, and you find out much later when it stalls on
  approvals. Check `argv` in the response.
- **Pass both `--model` and `--effort`, every time.** A spawned agent gets the
  user's saved default, not yours.
- **`--name` = the agent name**, so the session title matches the address.
- Impl starts with `--permission-mode plan`; QA and review with `auto`.
- `agent_pane_busy` straight after creating a tab means the shell isn't ready:
  wait a few seconds and retry on the same pane.
- Confirm the agent is in `herdr agent list` **with the cwd you meant**. A worker
  started in the wrong checkout works on the wrong branch, and its output looks
  plausible.

## Dispatching: two calls

1. Write the brief through a **quoted** heredoc to a temp file
   (`mktemp`), never an inline double-quoted string. Briefs are full of backticks,
   and an unquoted heredoc runs them in your shell.
2. Send it: `herdr agent prompt <name> "$(cat "$brief")"`, without `--wait`.
3. Then, in a **separate** call, arm the watcher (`phase-done.sh`) as a background
   job of your harness.

Never put a blocking call last in a compound command, and never escape one with
`&`: the agent then works with nothing watching it. Don't use `agent prompt --wait`
as the watcher either; sent to an agent mid-turn, it can hang without returning.

Phrase briefs plainly. Wording like "you have standing approval to proceed without
anyone" reads as creating an unsupervised agent and gets refused.

## Gates: `blocked` is ambiguous

`blocked` covers the plan dialog, a question form and ordinary permission prompts.
Never send keys on the status alone:

- Read it with `herdr agent read <name> --source visible` (other sources fail while
  blocked).
- **Check and act in one call**, so nobody else answers the gate between your read and
  your key:
  `herdr agent read <name> --source visible | grep -q '<expected text>' && herdr agent send-keys <name> enter`.
  A gate belongs to the human or to you, never both at once.
- **Plan dialog:** option 1 approves and continues in auto mode. To approve with
  changes, send `esc`, then send the feedback with `agent prompt`; the agent
  revises and shows the dialog again.
- **Question form:** a tab bar of questions plus a Submit tab. `left`/`right` switch
  tabs, `up`/`down` move, `enter` selects. It offers Submit while questions are
  still unanswered, so read the pane after each key. Report every question and its
  options to the human.
- **Ghost text** (predicted input shown in the box) looks like typing but isn't.
  Ignore it.

## Closing a stage

A worker that has reported is still live: a message wakes it, and it can keep
committing on a branch that has moved on. So when a stage reports:

1. Create the next stage's tab **first**: closing a workspace's last tab closes the
   workspace.
2. Ask any follow-up questions, then exit the worker and close its tab.

At teardown, exit the workers, check `git status --short`, and remove the worktree
with `herdr worktree remove` while one tab is still open. Never `--force` past files
you didn't create. Removing a worktree whose commits exist nowhere else discards
work; ask first.

## Watching

`phase-done.sh <agent> --worktree <path> --base <START>` samples every 30 s. It counts
a worker at rest when it is `done`/`idle` with no running shell and an unchanged pane
for 3 samples in a row.

| Outcome | Meaning | Do |
|---|---|---|
| FINISHED | at rest; prints the commits since base and the report's tail | check the board, read the report |
| BLOCKED | blocked on 2 samples | read the gate |
| IDLE-WITH-SHELL | idle for a long time but a shell is still listed | read the pane: a kept server (finished) or a long job (re-arm) |
| TIMEOUT | still working after `--max` seconds | re-arm |
| GONE | the agent is not listed | find out why |

A single `done` sample proves nothing: agents pass through `done` between turns
while a background shell runs.

## Process rules (paste into every brief, verbatim)

> Start anything long-lived as a background job of your harness. Never `&`, `nohup`
> or `( ... & )`. Stop what you started through the harness that started it, or by
> the pid you captured at spawn. Never signal a process by pattern (`pkill -f`,
> `pgrep -f | xargs kill`): every checkout's dev server has the same command line,
> so a pattern kill takes them all. Never stop or reuse a server or container you
> didn't start; if a port you need is taken, report it.
