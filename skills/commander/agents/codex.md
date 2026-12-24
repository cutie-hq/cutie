# commander worker agent: Codex

How to drive a Codex worker, and how to command as Codex. The backend gives
a worker a place to run and delivers keys and prompts; this file says what
to send.

- **Kind:** `codex`.
- **Instruction file:** AGENTS.md. Codex doesn't read CLAUDE.md: in a repo
  that has only CLAUDE.md, the brief says "the repo's instruction file is
  CLAUDE.md".
- **Stage skills:** Codex doesn't list the cutie MCP server's skills, but it
  reads one as an MCP resource. Brief each skill as the resource to read:
  "Read the review-loop skill from the cutie MCP server (the resource
  `skill://review-loop/SKILL.md`) and follow it: review T-12 against base
  <START>", and the `skill` skill as `skill://skill/SKILL.md`. A skill's
  helper files are resources beside it (`skill://commander/agents/codex.md`).
- **Models:** the team's model row's `codex:` value if it sets one, else the
  *model matrix*'s Codex column (SKILL.md's *Team rules (defaults)*), as the
  ids `codex -m` takes (`GPT-6.1 Sol` → `gpt-6.1-sol`).

## start

Launch args, after the backend's `--`, the same for every stage:

```bash
-m <model> -c model_reasoning_effort=<effort> -c plan_mode_reasoning_effort=<effort> \
  --approve-for-me --enable default_mode_request_user_input
```

- **`plan_mode_reasoning_effort` too:** entering Plan mode switches to that
  effort (default medium), not the one `-m` runs at.
- **`--approve-for-me`:** approval requests go to Codex's automatic review
  (workspace-write sandbox), the analogue of Claude Code's auto mode. A
  worktree's commits need it: the sandbox can't write the main checkout's
  `.git`.
- **`--enable default_mode_request_user_input`:** without it, a worker
  asking a question outside Plan mode gets a form that doesn't wait, and
  the question never reaches a gate.
- **Implement:** there is no launch flag for Plan mode. Once it has started,
  send `/plan` as a prompt.
- **Check before the brief:** the footer shows `<Model> <effort>` (e.g.
  `GPT-6.1 Sol medium · <worktree>`), and for implementation `Plan mode`
  at its right. Review and QA must not show `Plan mode`.

## Park and liaison (SKILL.md's *Parking and the liaison*)

- **Session ids**: your own is `$CODEX_THREAD_ID` in your shell; a worker's
  comes from the backend's listing (Herdr: `.agent_session.value`, once it
  has taken a turn).
- **Liaison** launch args, a fork of your session, opened on your history:
  `fork <your session id> -m <yours> -c model_reasoning_effort=<yours>
  --approve-for-me --enable default_mode_request_user_input`.
- **Resume** a lost worker: `resume <its session id>` plus its launch args.
  An impl worker past its plan gate gets no `/plan`.
- **Question tool** (the liaison's): `request_user_input`, never
  `request_user_input_async`, which doesn't wait for the answer. Its notes
  (`tab`) take the human's own answer.

## gates

- **Plan menu** (impl's plan gate): the plan, then `Implement this plan?`
  with three options. Herdr reports it as `done`, not `blocked`; its
  watcher matches it on screen. Read the plan in the menu or the report.
  - **Approve:** send the key `1` (`Yes, implement this plan`). It switches
    to Default mode and builds: that is the move from planning to building.
    Then check the footer: no `Plan mode`, the same model and effort.
  - **Approve with changes:** send the key `3` (`No, stay in Plan mode`),
    then the feedback as a prompt. The worker revises, and the menu comes
    back.
  - Never `2`: it implements in a fresh thread, without the conversation.
  - A plan that ends as a plain reply, with no menu, is at its gate too.
    To approve it, send the key `shift+tab` (Plan → Default), check the
    footer as for `1`, then send the build instructions as a prompt.
- **Question form** (`request_user_input`): reads as `blocked`. The
  recommended option is already selected. `↑`/`↓` move, `tab` adds notes,
  `enter` submits. Read every question and its options; who answers is in
  SKILL.md's *Gates*.
- **Queued question** (`request_user_input_async`): Codex may ask this way
  instead, and then keeps `working` while it waits. The screen shows
  `N question · shift+← to answer`. Send `shift+left` to open it, then answer it as a
  question form.
- **Permission prompts:** `--approve-for-me` routes them to Codex's
  automatic review, including cutie's tools that write (Codex asks before
  any MCP tool that writes). One that still shows: answer it when it
  matches the approved plan; anything unexpected goes to the human.

## Commanding as Codex

- **Waiting:** Codex has no background job that wakes you when it ends.
  Run `watch.sh` as a long-running command, and while it runs, wait on it
  with an empty `write_stdin` to its session at `yield_time_ms` 300000:
  about 12 polls an hour, each a turn. Its exit line arrives on the poll
  after it exits. Waiting on the human with no worker working (SKILL.md's
  *Waiting*): stop polling and end your turn. With nothing working
  `watch.sh` has no clock, and keeps running and renewing; poll it first
  when the human writes.
- **Stopping `watch.sh`** (before you complete, release or advance without
  `hold`): send ctrl-c (`\u0003`) through `write_stdin` to its session, and
  check it has ended.
- **Messages to you** (the liaison's `Decision posted on ...`) reach you
  between polls: stop `watch.sh`, act, re-arm.
- `qt` and the backend's commands need the network and the backend's
  socket. If your sandbox blocks one, run it with escalated permissions.
- Codex asks before each MCP tool that writes (claim, advance, comment).
  Unless your session runs with `--approve-for-me`, or the cutie entry sets
  `default_tools_approval_mode = "approve"`, each one waits on the human:
  say so once, at the start of the run.

## stop

Send `/quit` as a prompt, then confirm the agent is gone.
