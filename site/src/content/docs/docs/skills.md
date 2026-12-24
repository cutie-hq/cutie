---
title: "Agent skills"
description: "Skills served over MCP that teach agents how to work your board: day-to-day use, commander, review, QA and pair."
sidebar:
  order: 3
---

cutie doesn't just hold your tickets. It teaches your agents how to work them.
The same server that serves the board's tools serves a set of agent skills
(Agent Skills format: a `SKILL.md` plus helper files), so an agent that
connects already knows how to pick up a ticket, hand it on, review a branch,
run QA and pair with you. `cutie:commander` goes further: it works a whole board,
with one worktree, one worker agent per stage and one merge request per ticket.

Nothing is installed and nothing drifts. The MCP server serves the skills (the
MCP Skills extension, protocol 2026-07-28), so a host that supports it loads
them straight from `/mcp` or `qt mcp`, and they are as current as your server.
A host names each skill after the server it came from, so with the server
added as `cutie` (as `qt mcp setup` does) they are `cutie:skill`,
`cutie:commander` and so on. In Claude Code you run one as a slash command,
`/cutie:commander T-4`, or ask for it in words.

## The skills

| Skill | What it does |
|---|---|
| `cutie:skill` | The everyday one: how an agent uses cutie. Pick up work, carry it out, hand it on, and plan work as tickets with dependencies. |
| `cutie:commander` | Works a whole board: one worktree per ticket, a fresh worker agent per stage, plan gates, hand-offs and a merge request at the end.<br>`/cutie:commander T-4 T-7` takes hand-picked tickets and sends you the plan gates.<br>`/cutie:commander auto` decides the gates itself.<br>Both are [below](#commander-hand-picked-tickets). |
| `cutie:review` | One read-only review pass over a diff, findings ranked 🔴🟠🟡🔵. |
| `cutie:review-loop` | Review → fix → re-review until clean, then files pre-existing defects as linked tickets and hands the ticket on. |
| `cutie:mr-review` | After the merge request opens: answers its review bot (Cubic, CodeRabbit, ...) and CI, round by round, until it is ready to merge. [Below](#answering-a-merge-requests-reviewer). |
| `cutie:qa` | Adversarial QA: probes the running app, fixes what the change broke, hands the ticket on. |
| `cutie:pair` | Pairs with a human on a ticket in the live app: they steer, the agent makes the changes, then hands the ticket on built (to review) or decided (back to the queue). |
| `cutie:setup` | Sets the skills up for a repo and a machine: drafts `CUTIE.md`, installs `cutie:commander`'s scripts. |

The stage skills work on their own or under `cutie:commander`. Commander reads its
pipeline from the board (`describe_workspace`), so a board with other columns
needs no edits. The app workers run in is each person's own: commander detects it per
session (Herdr when `HERDR_ENV=1`, Orca in its terminals, Claude Desktop in its Code tab), so teammates can use different ones.

## commander: hand-picked tickets

```text
/cutie:commander T-4 T-7
```

You name the tickets and you stay the one who approves plans. commander is the
foreman and never does the work itself: it spawns a worker agent for each
stage, briefs it, watches it, and decides what happens next. Run it in the
session of the repo you want the work done in, on a strong model at high
effort, since it judges plans against your code.

For each ticket:

1. **Intake.** It reads the ticket and its plan (`get_plan`), claims it so no
   one else can, and orders the picks by their dependencies. A dependency that
   is outside your list and not done is reported, never skipped. A ticket with
   no clear "Done when" comes back to you before anything starts.
2. **Worktree.** It makes a worktree for the ticket's branch (`t-4-fix-login`)
   from the fresh default branch, runs your worktree setup command, and moves
   the ticket to the Active column.
3. **Implement, plan first.** An implementation worker starts in its agent's
   real plan mode, not just told to plan. It reads the ticket and comes back
   with a plan.
4. **Plan gate: you decide.** commander reads the plan against the code it
   touches and brings it to you with its judgement and a recommendation. You
   approve, or send changes. Your approval is recorded on the ticket as
   `Plan (approved by <you>)`, and the worker builds, tests and commits.
5. **Review.** A fresh worker runs `cutie:review-loop` on the branch until it is
   clean.
6. **QA, when routed.** A fresh worker runs `cutie:qa` against the running app. It
   runs for tickets labelled `qa:required`, for a UI-visible label such as
   `area:web`, or when you say `with QA`.
7. **Close-out.** commander checks the worktree is clean and runs the repo's
   fast checks itself, rebases onto the fresh base, pushes, and opens the merge
   request the way your repo says to. The description lists the *Calls made*:
   everything commander decided on your behalf. Then it completes the ticket,
   after step 8 when that runs.
8. **The merge request's reviewer, when your team has one.** With a *Merge
   request review* team rule, a fresh worker runs `cutie:mr-review` on the open
   merge request until it is ready or needs you. Then commander completes the
   ticket (or releases it for your post-merge job) and tells you which.

It never waits on you in a blocking prompt: when it needs you, it sends a
plain message and keeps the other tickets moving. Each worker is a fresh agent
with zero context, so the board is its memory: workers comment their own
decisions on the ticket, and commander comments only what they can't know.

**How a stage reports.** A worker ends its stage with one outcome comment,
posted last, after its final commit, and marked as the stage's result:
`add_comment` with `outcome: "passed"` or `"failed"` (`qt comment --outcome
passed "..."`). That comment is what commander waits for. Its watch wakes on an
outcome comment from anyone, its own workers' included, even though it ignores
its own side's ordinary comments. A worker that goes quiet without one is
never taken as done: commander reads its pane. A plain-text plan or question
there is a gate; a worker waiting on something (CI, a reviewer) is parked; only
a worker that stopped without an outcome is asked to post one. Leave `outcome`
off every other comment.

| Option | Effect |
|---|---|
| `with QA` | Run QA on these tickets whatever their labels say. |
| `workers: claude`, `opencode` or `codex` | The agent for the workers. The default is the same agent commander is. |
| `backend: <name>` | The app the workers run in: see [Where workers run](#where-workers-run). The default is the one detected for your session. |
| `impl: <model> <effort>` | The model and effort for the implementation worker, for this run. |

Models are always explicit. commander starts every worker with both a model and
an effort, from a built-in table for each agent that your team rules can
override per stage (implement, QA, review, conflict resolution).

## Answering a merge request's reviewer

`cutie:review-loop` reviews a branch before its merge request exists.
`cutie:mr-review` takes over once it is open, when a review bot such as Cubic
or CodeRabbit reviews it. Each round it waits for the bot's review and CI on
the newest commit, and judges each comment against the code. It fixes the
ones that hold up, in one commit pushed to the merge request's own branch,
and declines the rest with a reason. It then answers every thread and
resolves the bot's. It stops when every finding on the newest commit is fixed
or answered and CI is green, when what's left needs you, or after five
rounds, and reports with an outcome comment. It never merges.

The skill works with any host and any bot. How yours behaves goes in the
*Merge request review* team rule: the bot, how its review starts, and the
commands to wait for it, read it, reply, resolve and read a failed CI job.
`cutie:setup` proposes the row when it finds a bot. Run it yourself after you
open a merge request (`/cutie:mr-review T-12`), or let commander run it at
close-out. Without the rule (the default is `none`), commander's close-out ends
once the merge request is open.

## commander auto: it decides the gates

For the brave: hand commander the plan gates too, and read the results in the
merge requests. You still merge.

```text
/cutie:commander auto T-4 T-7
/cutie:commander auto
/cutie:commander auto max 3 labels area:web with plan review
```

`auto` doesn't work in Claude Desktop: run your workers in Herdr or Orca for it (see
[Where workers run](#where-workers-run)).

`auto` is the same pipeline with one difference: commander makes the calls.
Instead of sending you each plan, it approves a plan that does what the ticket
asks, with its own feedback where the plan misreads the code, and answers the
workers' ordinary questions from the ticket, its comments and the code. It
records each plan on the ticket as `Plan (approved by commander)` and lists
every call it made in the merge request, which is your checkpoint.

`auto` comes in two forms:

- **With ticket ids**, `/cutie:commander auto T-4 T-7`: your hand-picked tickets, with
  the gates decided for you.
- **Without ids**, `/cutie:commander auto`: it works the queue. It keeps up to N
  tickets moving at once, filling each free slot with the most urgent ready
  ticket. A slot frees when a ticket finishes or is sent back. It stops when
  the queue is empty, when you say so, or when only blocked tickets remain, and
  then reports what completed, what was sent back, and what it never started.

| Option | Effect |
|---|---|
| `max N` | Tickets in flight at once. The default is 5; use fewer if your dev server or end-to-end tests can't run twice at once. |
| `labels a:b,...` | Only take tickets with these labels. |
| `with plan review` | Send plan gates to you as usual, and decide everything else. |
| `with QA`, `workers:`, `backend:`, `impl:` | As above. |

Some things always go to you, in every form:

- a product decision the ticket and the code don't settle, where the options
  differ in what users get;
- an irreversible change to user data, anything about money, privacy, security
  or legal policy, a new external service, or anything that costs money;
- a plan far more complex than the ticket implies, or a ticket that rests on
  something false;
- merging, anything destructive outside the worktrees, and filing tickets
  beyond a worker's drafts.

commander doesn't stall the session for these. It **parks** the ticket (a
`hitl` label and a comment) and opens a **liaison**: a separate agent session
where you decide, with the options and a recommendation, while the other
tickets keep going. Once you decide, the liaison writes the decision on the
ticket and the worker carries on from it.

In the queue form, commander only ever claims tickets assigned to you or to
no one, and a ticket it sends back goes on a passed-over list for the run, so
it doesn't take the same one again.

## Where workers run

commander doesn't run its workers itself. It runs them inside an app you
already use, which gives each worker a place to work and lets commander start
it, send it a brief, see when it finishes or stops at a gate, and close it.
Nothing new is installed or hosted: it is the app on your machine, driven from
your session.

| App | Status |
|---|---|
| [Herdr](https://herdr.dev) (Recommended) | Supported. It needs `herdr` and `python3` on your `PATH`, and a session started inside Herdr (`HERDR_ENV=1`). |
| [Orca](https://orca.dev) | Supported. It needs `orca` and `python3` on your `PATH`, and a session started in an Orca terminal, on the desktop or under `orca serve`. |
| Claude Desktop | Supported\*, in its Code tab. It needs `python3` on your `PATH`. |
| Others | Coming soon. |

\* `/cutie:commander auto` does not work in Claude Desktop, with or without
ticket ids. Name the tickets and approve each plan yourself, or use Herdr or
Orca.

In Orca, each ticket gets its own workspace, and each worker a terminal in it
named after its stage and ticket (`impl-t12`). You can open one to watch, or
answer its question there. commander adds the repo to Orca if it isn't there yet.
When a ticket needs your decision, commander opens a terminal in its own workspace
(`hitl-t12`) that asks you, and says so in the workspace's comment. To run
commander itself on OpenCode in Orca, start it with `opencode --standalone`:
otherwise all your OpenCode sessions share one server, and Orca can't tell them
apart.

In Claude Desktop, workers are Claude Code sessions nested under commander's,
each in its ticket's worktree:

- **They all start at once.** The app lets commander start sessions only on a
  turn you typed, so it starts every worker the run needs when you run the
  command. Each waits until commander briefs it.
- **You answer in commander's session.** It brings you each plan, and any
  question a worker has, and passes your answer on. Permission prompts are
  yours to answer in the app.
- **Finished workers are archived if you agree.** Commander asks when it brings
  you the plan. If you don't agree, its report lists the ones left open.

Which app is a personal choice, not a team rule, so one teammate can use Herdr
while another prefers a desktop app. commander uses the one that is available
in your session, asks which if several are, and stops and lists the ones it
supports if none is. If you always want a particular one, say so in your own
user-level instruction file, not in the repo.

The app is separate from the agent that works in it. Any supported agent can
be a worker in any supported app (except Claude Desktop, which runs only
Claude Code), and by default workers are the same agent as the commander.
Name another with `workers:`.

| Worker agent | `workers:` | Status |
|---|---|---|
| Claude Code | `claude` | Supported |
| OpenCode | `opencode` | Supported |
| Codex | `codex` | Supported |
| Others | | Coming soon |

## Where they load

- **Claude Code** 2.1.332 or newer, in an interactive terminal (including
  JetBrains) and in the Desktop app's Code tab. Also claude.ai and VS Code
  Copilot Agent Host sessions.
- **OpenCode** 2.4.2 or newer with `experimental.mcp_skills` on. A
  project-level `qt mcp setup` sets it; after a user-level one, set it
  yourself (see [Connect your agents](/docs/guides/connect-agents/)).
- **Codex** (0.174) doesn't list them, but reads one when asked for it as an
  MCP resource (`skill://commander/SKILL.md` from the cutie server).
  Commander's Codex workers are briefed that way.
- **Not yet:** `claude -p`, the Agent SDK, cloud sessions, Claude Code on
  Bedrock, Vertex or a custom base URL, Cursor and Gemini. Those clients get
  the tools but no skills until they support the extension.
- Claude Code also needs feature flag fetching on: with `DO_NOT_TRACK` or
  `DISABLE_TELEMETRY` set (in the shell or a settings `env`), it shows the
  tools but no skills, and `/status` has a *Features* row naming the variable.

## Setting up

Run the `cutie:setup` skill once per repo and once per machine. It does two things.

- **It drafts `CUTIE.md`.** This file holds your team's choices, which
  the skills read over their defaults. It is meant to be committed, so the
  whole team works the same way, and it sits at the repo root beside
  `AGENTS.md`.
  - Its *Team rules* table overrides `cutie:commander`'s rows of the same name: which
    status runs which skill, when QA runs, the Active column, complete on
    merge, the worktree setup command, the merge request convention, the
    merge request's review bot, and the models per worker.
  - Its *Labels* section adds to the label conventions in `cutie:skill`, for
    example which project this repo uses.
  - `cutie:setup` drafts the file from your board and the repo's `CLAUDE.md` and
    confirms it with you. Edit it by hand any time; that never changes what
    the server serves.
  - Personal variations go in `CUTIE.local.md` beside it: the same shape,
    gitignored (`cutie:setup` adds the entry when it creates the file). Its
    team rules override `CUTIE.md`'s row by row, and its labels add to them
    and win. A worktree sees it only if your worktree setup command copies it
    in.
  - Team rules and label conventions in your `AGENTS.md` or `CLAUDE.md` count
    too, below both files and above the skills' defaults.
- **It installs `cutie:commander`'s scripts.** They have to be on disk to run, so
  `cutie:setup` writes them to `${XDG_DATA_HOME:-~/.local/share}/cutie/commander/`
  and verifies each against the skill's `scripts.sha256`.
  - Commander checks that copy once per session. When it is missing or stale,
    for example after a server upgrade, commander rewrites and re-verifies it
    itself and tells you in one line. You hear more only if that fails.
  - The scripts are product code that ships with the server. To change how
    commander behaves, use the team rules in `CUTIE.md`. A local edit
    to a script is replaced the next time `cutie:setup` or commander refreshes
    the copy.

A skill's files change only when the server's do. A host that asks before
loading a skill (Claude Code outside auto mode) asks again for a new version.

## What the skills expect from your machine

The skills use what your repo and machine already have. `cutie:setup` doesn't check
for any of it yet.

- **`cutie:commander`** needs an [app to run its workers in](#where-workers-run): Herdr,
  which needs `herdr` and `python3` on your `PATH`, Orca, which needs `orca` and
  `python3`, or Claude Desktop, which
  needs `python3`. It also needs `git` for worktrees and
  pushing, and it opens each merge request the way your repo says to, so any
  CLI that needs (such as `gh` or `glab`) has to be installed and signed in.
- **`cutie:qa`** runs the app the way your repo's `CLAUDE.md`, `AGENTS.md` or README
  says to. For a change you can only see in a browser, the agent needs a
  browser tool, such as a Playwright MCP server or the Playwright CLI. The
  skill doesn't install one, and a backend-only repo has no use for it.
- **`cutie:mr-review`** talks to your code host through its CLI (such as `gh`
  or `glab`), which has to be installed and signed in with the right to push
  the branch and reply to reviews.
- **`cutie:review-loop`** checks its fixes with your repo's own commands, the ones
  `CLAUDE.md`, `AGENTS.md` or the README name for tests, vet and lint.
