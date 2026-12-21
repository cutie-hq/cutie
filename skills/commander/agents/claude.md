# commander worker agent: Claude Code

How to drive a Claude Code worker. The backend gives it a place to run and
delivers keys and prompts; this file says what to send.

- **Kind:** `claude`.
- **Instruction file:** CLAUDE.md.
- **Stage skills:** it loads them from the cutie MCP server (Claude Code
  names them `<server>:<skill>`). Brief a stage skill in words ("Use the
  review-loop skill from the cutie MCP server: review T-12 against
  base <START>"), not as a typed `/command`: a just-started session may not have
  listed the server's skills yet, and a typed command then fails as unknown.
  In plan mode Claude Code asks before it loads any MCP skill, whatever the
  allow rules say, and the prompt stalls the worker. So the impl brief says
  to read the `skill` skill as the MCP resource `skill://skill/SKILL.md`.

## start

Launch args, after the backend's `--`:

```bash
--name impl-t12 --permission-mode plan --model <model> --effort <effort> --settings '{"promptSuggestionEnabled":false}'
```

- **Pass both `--model` and `--effort`, every time**, from the team's model rows.
  A spawned agent otherwise gets its user's last `/model` choice, not yours.
- **`--name` = the agent name**, so the session title matches the address.
- Impl starts with `--permission-mode plan`; review and QA with `auto`; a
  pairing agent with neither, in the default mode.
- **Workers (impl, review, QA, conflict resolution) pass
  `--settings '{"promptSuggestionEnabled":false}'`.** Otherwise Claude Code puts
  a predicted next prompt in the input box after each turn, and on screen it
  looks like typing that was never sent. `--prompt-suggestions false` doesn't
  turn it off in an interactive session. `--settings` adds to the user's own
  settings rather than replacing them. A pairing agent doesn't pass it: a
  person types into that one.
- Check: the response's `argv` carries every flag, `--settings` included.
  Without them the start still succeeds, in the default mode.
- **Under Claude Desktop** there are no launch args: `name`, `model`,
  `effort` and `permission_mode` are `start_session` fields, and
  `backends/claude-desktop.md` says how to start (every worker on standby,
  on the human's turn), verify, gate (a planner, then a builder) and resume.
  `--settings` has no counterpart there and isn't needed, since nothing
  reads a screen.

## Park and liaison (SKILL.md's *Parking and the liaison*)

- **Session ids**: your own is `$CLAUDE_CODE_SESSION_ID` in your shell; a
  worker's comes from the backend's listing (Herdr: `.agent_session.value`).
- **Liaison** launch args, a fork of your session in the default mode:
  `--resume <your session id> --fork-session --name hitl-t9 --model <yours> --effort <yours>`.
- **Resume** a lost worker: its launch args in the mode it had (an impl worker
  past its plan gate: `auto`, not `plan`), plus `--resume <its session id>`.
- **Question tool** (the liaison's): `AskUserQuestion`; its "Other" takes the
  human's own answer.

## gates

- **Plan dialog** (impl's plan gate): the plan is in a plan file the dialog
  names. A long plan scrolls inside the dialog (a `↓` marker), so the screen,
  and the watcher's `BLOCKED` output, show only part of it: read the file.
  Option 1 approves and continues in auto mode: that is the move from planning
  to building. Send the key `1`. To approve with changes, send `esc`, then send
  the feedback as a prompt; the agent revises and shows the dialog again.
- **Question form:** a tab bar of questions plus a Submit tab. `left`/`right`
  switch tabs, `up`/`down` move, `enter` selects. It offers Submit while
  questions are still unanswered, so read the screen after each key. Read
  every question and its options; who answers is in SKILL.md's *Gates*.
- **Permission prompts:** answer ones that match the approved plan; anything
  unexpected goes to the human.
- A backend that reads status may see the plan dialog as `idle` or `done`, not
  `blocked`; Herdr's watcher also matches it on screen.

## stop

Send `/exit` as a prompt, then confirm the agent is gone.
