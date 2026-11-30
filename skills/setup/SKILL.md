---
name: setup
description: Set up quick-ticket's skills for this repo and this machine - draft or update the repo's .claude/quick-ticket.md (the team's rules for commander and label conventions for quick-ticket) from the board and the repo, and install the scripts commander runs. Use after connecting the quick-ticket MCP server, for "set up quick-ticket", "tailor the quick-ticket skills", or when commander says its scripts are missing or stale.
---

# setup

quick-ticket's skills (quick-ticket, commander, review-loop, review,
qa, pair and this one) come from the quick-ticket MCP server, the same for
every team. Two things make them work here, and you can do either one alone:

1. **Team settings**: the repo's `.claude/quick-ticket.md`, which the skills read
   over their defaults. Once per repo, and again when the team's choices change.
2. **commander's scripts**: a local copy of the scripts it runs. Once per
   machine, and again when commander says the copy is missing or stale.

Asked for one ("the scripts are stale"), do that one. Otherwise do both.

## 1. Team settings: `.claude/quick-ticket.md`

The file sits at the root of the main checkout (from a worktree: the parent of
`git rev-parse --path-format=absolute --git-common-dir`). Its shape:

```markdown
# quick-ticket

Team settings read by the quick-ticket MCP server's skills; they override those
skills' defaults. Edit by hand or rerun the setup skill.

## Team rules

| Rule | Value |
|---|---|
| Complete on merge | on |

## Labels

This repo's tickets go in project `T` (Main). ...
```

- **Team rules** holds rows of commander's *Team rules* table, with the same
  Rule names. A row here replaces that default. Leave out any row the team keeps
  as the default.
- **Labels** is prose that adds to quick-ticket's *Labels* section and wins where
  the two differ: which project this repo uses, and the team's own labels and
  what they route.

**Draft it from what you can read.** Read `describe_workspace` (statuses,
labels, projects), the repo's instruction file (CLAUDE.md, AGENTS.md) and README,
commander's *Team rules* defaults, and any existing `.claude/quick-ticket.md`.
The skills were once named with a `qt-` prefix (`qt-review-loop`, `qt-qa`): in
an existing file, rename them to today's names.
Then decide each of these, stating a row only where the team differs from the
default:

- **Stage skills**: which statuses run which stage skill.
- **QA runs for**: which label marks UI-visible changes. QA runs after review.
  On a board with no QA status it runs in the review status, so don't ask the
  team to add one.
- **Active column**: by default the board's first active status with no stage
  skill (e.g. `in_progress`), where tickets sit while being implemented. Keep
  that unless the team says otherwise.
- **Complete on merge**: on when the repo's CI runs `qt done --merged` after
  merges to the default branch. Close-out then leaves the ticket in the status
  of its last stage, unleased, for that job to complete. Off otherwise.
- **Worktree setup**: the command that makes a fresh worktree of this repo ready
  to work in (gitignored dependencies, generated files). Look for a setup script
  or a documented bootstrap command and propose it. If there is none, ask whether
  a fresh worktree needs setup, and offer to draft a script at the repo root
  (idempotent, quiet on success, safe to rerun in an existing worktree). Else
  `none`.
- **Merge request**: the repo's convention, from its instruction file.
- **Models and efforts** for each worker (Implement, QA, Review, Conflict
  resolution). Propose the defaults for the agent you are running in: Claude
  Code (CLI or desktop app) defaults to Anthropic models (commander's
  `claude:` values); Codex or OpenCode defaults to OpenAI models (GPT-6.1 Sol,
  at the same efforts: commander's `opencode:` values).
  Give one value per agent when the team's workers run on more than one
  (`claude: Opus, high · opencode: GPT-6.1 Sol, high`). Ask which the team
  wants.
- **Project**: when the workspace has several projects, ask which one this
  repo's tickets go in and say so under *Labels*. If the `qt` CLI is installed
  and the board is hosted (a local board, from `qt init`, has no project
  mapping), also run `qt config set project <PREFIX>` in the repo so its
  commands default to it.

Ask only what you can't read. Show the draft, confirm it, write it, and suggest
committing it so every teammate and every worktree gets it. A team that
gitignores `.claude` keeps it local; commander then passes its path to
workers, whose worktrees lack it.

**Local copies of the skills.** Earlier quick-ticket versions installed the
skills as files, which now duplicate the served ones. Look for directories named
after any of these skills, or after their old names (`qt-commander`,
`qt-review-loop`, `qt-review`, `qt-qa`, `qt-pair`), in `.claude/skills/` and
`.opencode/skills/` in the repo, and in `~/.claude/skills/` and
`~/.config/opencode/skills/`. For each copy found:

- carry its team edits into the file: Team rules rows that differ from the
  defaults, and Labels additions;
- point out any other local edits, such as changed workflow text, rather than
  dropping them silently: they belong upstream or nowhere;
- then offer to delete the copy.

## 2. commander's scripts

commander runs `watch.sh` and each backend's watcher (e.g.
`backends/herdr-phase-done.sh`). A served skill has no files on disk, so the
scripts run from a local copy in one fixed place per user:

```bash
${XDG_DATA_HOME:-$HOME/.local/share}/quick-ticket/commander/
```

1. Read `skill://commander/scripts.sha256` from the quick-ticket MCP server.
   It lists each script's path within the skill and its sha256.
2. Read each listed script (`skill://commander/<path>`). Write it to the same
   relative path under that directory, byte for byte: no reformatting, and no
   whitespace or final-newline changes. Write the manifest beside them as
   `scripts.sha256`.
3. Verify in that directory: `sha256sum -c scripts.sha256` (macOS:
   `shasum -a 256 -c scripts.sha256`). Rewrite any file that fails, once. If it
   still fails, report it and stop.
4. An older copy may sit beside it in `quick-ticket/qt-commander/`. Nothing
   reads it any more: offer to delete it.

The scripts are product code, not settings: don't edit the local copies. A
changed copy reads as stale, and this skill overwrites it. Changes go upstream
into quick-ticket's `skills/commander/`.

## Finish

Report what you wrote, which rows differ from the defaults, any local copies you
found and what happened to each, and whether the scripts verified.
