#!/usr/bin/env bash
# Bootstrap a fresh checkout or worktree: install what git doesn't carry, so
# `make test` and `cd web && npm run check` work with nothing else run.
#
# Today that is the web UI's dependencies (npm ci in web/, whose prepare step
# runs svelte-kit sync). Go modules and Playwright's browsers live in shared
# caches under ~, and `make test` doesn't need bin/, so neither is done here.
#
# In a linked worktree it also copies the main checkout's CUTIE.local.md
# (personal cutie settings, gitignored) when the worktree has none yet; an
# existing copy is never overwritten.
#
# Safe to re-run from anywhere inside the checkout: it skips npm ci while
# web/package-lock.json matches the one it last installed. Silent on success.
set -euo pipefail

die() {
	printf 'setup-worktree: %s\n' "$*" >&2
	exit 1
}

root=$(git rev-parse --show-toplevel 2>/dev/null) || die "not inside a git checkout"
cd "$root"

command -v npm >/dev/null || die "npm not found: install Node 22 (needed for web/)"

# The stamp lives in node_modules, so any npm ci wipes it and the next run
# reinstalls; a lockfile change does the same.
stamp=web/node_modules/.setup-worktree-lock.json
if ! cmp -s web/package-lock.json "$stamp"; then
	log=$(mktemp)
	trap 'rm -f "$log"' EXIT
	if ! (cd web && npm ci --prefer-offline --no-audit --no-fund) >"$log" 2>&1; then
		cat "$log" >&2
		die "npm ci failed in web/ (output above)"
	fi
	cp web/package-lock.json "$stamp"
fi

# The main checkout is the first entry `git worktree list` prints; in the
# main checkout itself that is $root and there is nothing to copy.
main=$(git worktree list --porcelain | sed -n '1s/^worktree //p')
if [[ $main != "$root" && -f $main/CUTIE.local.md && ! -e CUTIE.local.md ]]; then
	cp "$main/CUTIE.local.md" CUTIE.local.md
fi
