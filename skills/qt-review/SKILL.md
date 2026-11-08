---
name: qt-review
description: One thorough, read-only code review pass over a local git diff against a base commit, reported as a severity-ranked list (🔴🟠🟡🔵) with a tally line first. Use when asked to review a branch or diff, or when qt-review-loop runs a pass. Never edits files.
---

# One review pass

Review the local diff and report findings. **Never change anything**: no edits, and
no git command that changes state (commit, add, stash, checkout, reset, rebase,
push). `git diff`, `log`, `show` and `blame` are fine.

## Scope

- You are given a **BASE** commit. Review `git diff <BASE>`: every committed and
  uncommitted change since it. With no BASE, use the merge-base with the default
  branch (`git merge-base HEAD origin/HEAD`).
- Read the repo's `CLAUDE.md` / `AGENTS.md` / README first. The invariants and
  conventions they state are review criteria.
- Read surrounding code as needed. Judge the code as it stands; don't speculate
  about how it got there.

## Verifying

Use the repo's own commands (typecheck, lint, a single test). A reproduction against
the running code beats an argument. **Don't run the full test suite**: the caller
runs it before every commit. Follow the repo's rules for how commands must run.
State exactly what you ran.

## Output

The reader must know within five seconds whether they need to act. Open with the
tally and the must-fix list, before any prose:

```
`🔴 2` `🟠 3` `🟡 1` `🔵 4` — 12 files, ~400 lines. `make vet` clean, 1 targeted test run.

**Must fix:** `api/store.go:64` · `api/drive.go:249`
```

The tally line is always first, even when every count is 0, because callers parse
it. Counts are findings, not files. **Must fix** lists every 🔴 by `file:line`
only; omit the line when there are none. Never imply verification you didn't do.

### Severity

| | Means |
|---|---|
| 🔴 | Broken, exploitable, or ships a wrong result. Merging is a mistake. |
| 🟠 | Real defect, bounded blast radius. Fix before it spreads. |
| 🟡 | Correctness-adjacent, cheap to fix, safe to defer. |
| 🔵 | Style, context, praise. Ignorable by design. |

Rank honestly. Inflated severity destroys the one thing this format buys: a reader
who trusts 🔴 enough to stop. An empty review is a valid result.

### Finding shape

```markdown
🔴 **`path/file.go:60-70` — the defect, as one sentence.**
Why it is wrong, in at most two sentences.
> optional: one line of real, observed evidence (error text, failing assertion)

**Fix:** what to change, in at most two sentences.
```

- The headline states the defect, not the topic.
- No finding without a `file:line`; otherwise it's 🔵.
- Cut the derivation: the conclusion and the line, not your reasoning.

### Sections

Three sections, findings ordered 🔴 → 🟠 → 🟡, with all 🔵 bucketed at the end of
each. A section with nothing says "Nothing."

1. **General**: correctness, edge cases, readability, maintainability, performance.
2. **Security**: injection, input validation at boundaries, secrets, authn/authz,
   unsafe use of user-controlled data.
3. **Tests**: do they test what their names claim? Real behaviour, not
   implementation details; real dependencies over mocks (never mock the database);
   missing cases for the changed paths.

### 4. Pre-existing defects

Defects the change **did not cause** go in a fourth section, as one of two kinds:

- 🔧 **fix inline**: only if trivial (a few lines), in this repo, off the security
  list above, loosening nothing, and with an obvious, settled fix. At most 3 per
  review. Give the exact **Fix:** line; the caller applies it as its own commit.
- 📋 **ticket draft**: everything else. Give `file:line`, a one-sentence defect,
  an **abstract** (one or two plain sentences without code identifiers or paths:
  what is wrong, who it affects, what fixing it achieves), the impact, evidence if
  observed, and whether the cause is **confirmed** (read in code or reproduced) or
  **suspected**.

Never draft style opinions or wishes.
