# commander worker agent: OpenCode

How to drive an OpenCode worker. The backend gives it a place to run and
delivers keys and prompts; this file says what to send.

- **Kind:** `opencode`.
- **Instruction file:** AGENTS.md.
- **Stage skills:** OpenCode 2.4.2+ loads them from the cutie MCP server
  only with `experimental.mcp_skills` true, which a project-scope `qt mcp setup`
  writes into the repo's `opencode.json(c)`. When the worktree's
  `opencode.json(c)` (or the user's global config) has it on, brief a stage skill in words as for
  Claude Code ("Use the review-loop skill from the cutie MCP server:
  review T-12 against base <START>"). Otherwise the worker works from the
  brief and the ticket alone.

## start

The TUI takes no model, effort or mode flag. Set them on a **session** before
the worker's first turn, through the OpenCode server API (`opencode api`), which
your workers share with you.

1. **Create the session**, never by sending a throwaway prompt:

   ```bash
   opencode api post /api/session --data '{"title":"impl-t12",
     "location":{"directory":"<worktree>"},"agent":"plan",
     "model":{"providerID":"<provider>","id":"<model>","variant":"<effort>"}}'
   ```

   Read its id from `.data.id`. Implementation uses the built-in `plan` agent
   (real plan mode, not Build with a "plan first" brief); review, QA and pairing
   use `build`. Effort is the model's variant; the valid ones come from
   `opencode api get /api/model`.
2. **Launch args**, after the backend's `--`: `--session <ses>`, plus `--auto`
   for review and QA.
3. **Check before the brief:** read the session back and verify its agent and
   the exact model and variant, and that the visible TUI shows the same mode
   (Plan for implementation).

**An existing worker** (re-dispatched, or started without a session): find its
session in `opencode api get /api/session` by `.data[].location.directory` = the
worktree (and the title, when several stages share it). Switch it with
`opencode api post /api/session/<ses>/model --data '{"model":{...}}'` and
`opencode api post /api/session/<ses>/agent --data '{"agent":"plan"}'` (204
each), then check as in step 3. Switches apply from the next turn.

## Park and liaison (SKILL.md's *Parking and the liaison*)

- **Session ids**: your own is `$OPENCODE_SESSION_ID` in your bash tool. Herdr
  reports none for OpenCode agents, so find a worker's as for *An existing
  worker* above (by its worktree directory and title).
- **Liaison**: fork your session, then launch it with `--session <fork id>`
  (it opens on the fork, with your model and history):

  ```bash
  opencode api session.fork --param sessionID=$OPENCODE_SESSION_ID -d '{}'   # .data.id
  ```

- **Resume** a lost worker: launch it with `--session <its session id>`, plus
  `--auto` for review and QA.
- **Question tool** (the liaison's): `question`; its "Type your own answer"
  takes the human's own answer.

## gates

Its question forms and permission prompts read as `blocked`; at rest it shows
either `done` or `idle`.

- **Question form** (the plan gate): the plan and numbered options, the
  recommended one already selected. `↑`/`↓` moves, `enter` submits, `esc`
  dismisses. To approve with changes, send `esc`, then the feedback as a prompt;
  the worker revises and shows the form again. Read the plan and its options;
  who answers is in SKILL.md's *Gates*.
- **Plan in a plain reply** (the plan gate, too): the `plan` agent often ends
  its turn with the plan and a request for approval instead of a form, so the
  watcher reports it at rest (`FINISHED`), not `BLOCKED`. A worker in `plan`
  that comes to rest is at its plan gate: read the plan from its report. To
  approve with changes, send the feedback as a prompt while it stays in `plan`.
- **Plan to build, only after approval.** Keep the session in `plan` while the
  plan is under review. After approval, switch it with
  `opencode api post /api/session/<ses>/agent --data '{"agent":"build"}'`, check
  that the session and the visible TUI say Build with the intended model and
  variant, then answer the form or send the approved build instructions. An
  answer alone does not change the mode.
- **Permission prompts** (only under configs stricter than the default): answer
  ones that match the approved plan; anything unexpected goes to the human.

## stop

Send the key `ctrl+c`, spelled exactly so (`ctrl-c` is rejected): it exits the TUI cleanly. Then confirm the agent is gone.
