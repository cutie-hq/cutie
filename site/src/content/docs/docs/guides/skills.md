---
title: "Agent skills"
description: "Skills served over MCP that teach agents how your team works: commander, review, qa and more."
sidebar:
  order: 4
---

cutie ships agent skills (Agent Skills format: a `SKILL.md` plus
helper files) that teach agents how your team uses cutie. The MCP
server serves them (the MCP Skills extension, protocol 2026-07-28), so a host
that supports it loads them straight from `/mcp` or `qt mcp`, with nothing to
install or upgrade. A host names each one `<server>:<skill>`: with the server
added as `cutie`, Claude Code shows `cutie:commander`, which
you can run as `/cutie:commander T-4` or ask for in words.

**Where they load.** Claude Code 2.1.332+ in an interactive terminal (incl.
JetBrains) and in the Desktop app's Code tab, claude.ai, and VS Code Copilot
Agent Host sessions, and OpenCode 2.4.2+ with `experimental.mcp_skills` on
(a project-scope `qt mcp setup` sets it; after a user-scope one, set it
yourself: see [`qt mcp setup`](/docs/guides/connect-agents/)). Codex (0.174) doesn't list them, but
reads one when asked for it as an MCP resource (`skill://commander/SKILL.md`
from the cutie server): commander's Codex workers are briefed that way.
**Not** yet in `claude -p`, the Agent SDK, cloud sessions, Claude Code on
Bedrock, Vertex or a custom base URL, Cursor or Gemini. Those clients get
the tools but no skills until they support the extension. Claude Code also needs feature flag fetching on: with
`DO_NOT_TRACK` or `DISABLE_TELEMETRY` set (in the shell or a settings `env`),
it shows the tools but no skills, and `/status` has a *Features* row naming
the variable.

| Skill | What it does |
|---|---|
| `skill` | Day-to-day use: claim, work, hand off, plan work as tickets. |
| `commander` | Drives tickets through the board's stages with worker agents (one worktree per ticket, plan gates, explicit hand-offs, merge requests). Hand-picked tickets have their plans reviewed by the human; with `auto`, from a list or the ready queue, it decides routine gates itself and escalates only what needs a human. Either way, it lists its calls in the merge request. Workers are Claude Code, OpenCode or Codex agents, run through a pluggable backend: [Herdr](https://herdr.dev) today, more to come. |
| `review` | One read-only review pass over a diff, findings ranked 🔴🟠🟡🔵. |
| `review-loop` | Review → fix → re-review until clean, then files pre-existing defects as linked tickets and hands the ticket on. |
| `qa` | Adversarial QA: probes the running app, fixes what the change broke, hands the ticket on. |
| `pair` | Pairs with a human on a ticket in the live app: they steer, the agent makes the changes, then hands the ticket on built (to review) or decided (back to the queue). |
| `setup` | Sets the skills up for a repo and a machine: drafts `.claude/cutie.md`, installs `commander`'s scripts. |

The stage skills work on their own or under `commander`. Commander reads
its pipeline from the board (`describe_workspace`), so a board with other
columns needs no edits. The backend is each person's own: commander detects
it per session (Herdr when `HERDR_ENV=1`), so teammates can use different
ones.

**Setting up.** Run the `setup` skill once per repo and once per machine.

- **`.claude/cutie.md`** holds the team's choices, read by the skills
  over their defaults. It sits at the repo root, and you commit it. Its *Team
  rules* table overrides `commander`'s rows of the same name: which status
  runs which skill, when QA runs, the Active column, complete on merge, the
  worktree setup command, the merge request convention, and the models per
  worker. Its *Labels* section adds to the `skill` skill's label conventions
  (e.g. which project this repo uses). `setup` drafts the file from your
  board and the repo's CLAUDE.md and confirms it with you. Edit the file by
  hand any time; that never changes what the server serves.
- **`commander`'s scripts** (`watch.sh`, `backends/herdr-phase-done.sh`)
  have to be on disk to run, so `setup` writes them to
  `${XDG_DATA_HOME:-~/.local/share}/cutie/commander/` and verifies
  each against the skill's `scripts.sha256`. Commander checks that copy once
  per session and asks you to rerun `setup` when it is missing or stale,
  for example after a server upgrade. The scripts are product code, not
  settings: a local edit reads as stale and `setup` overwrites it, so
  changes go upstream in `skills/commander/`.

A skill's files change only when the server's do. A host that asks before
loading a skill (Claude Code outside auto mode) asks again for a new version.
