package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

// examples are the "Examples:" of each command's --help, keyed by the command
// path under qt. The CLI reference on the site is generated from --help
// (site/scripts/gen-cli-reference.mjs), so what is written here is what the
// docs show; TestExamplesNameRealCommands keeps the keys honest. A command
// that sets its own Example keeps it.
var examples = map[string]string{
	"new": `  qt new "Fix the login redirect" -p 1 -l kind:bug -l area:web
  qt new "Add CSV export" --parent T-12 --dep T-14 -b "Done when: /export returns a CSV"
  qt new "Write the spec" --body-file spec.md --assignee me`,
	"ls": `  qt ls --ready                        # what can be claimed now
  qt ls -s in_review -l area:api       # one status, one label
  qt ls -q "login redirect"            # full-text search
  qt ls --assignee me,- --order priority
  qt ls --blocked`,
	"get": `  qt get T-12
  qt get T-12 -f +body,+comments
  qt get                               # the ticket this branch is named after`,
	"edit": `  qt edit T-12 --status in_review --add-label qa:required
  qt edit T-12 --title "Fix the login redirect loop" -p 0
  qt edit T-12 --add-dep T-9 --rm-dep T-3
  qt edit T-12 --add-link mr=https://github.com/acme/app/pull/41
  qt edit T-12 --if-version 4 --assignee ""   # only if nobody changed it since you read it`,
	"claim": `  qt claim --next                      # the most urgent ready ticket
  qt claim --next -l area:api --ttl 30m
  qt claim T-12 T-13                   # both, or neither
  qt claim                             # the ticket this branch is named after`,
	"advance": `  qt advance T-12                      # to the next status
  qt advance T-12 --to in_review
  qt advance T-12 --to in_review --hold   # keep your lease there`,
	"done": `  qt done T-12
  qt done                              # the ticket this branch is named after
  qt done --merged                     # in a post-merge CI job: the tickets in the merge commit`,
	"release":   `  qt release T-12`,
	"heartbeat": `  qt heartbeat T-12`,
	"plan":      `  qt plan T-1                          # waves of work that can run in parallel`,
	"history":   `  qt history T-12`,
	"rm":        `  qt rm T-12                           # admin; cannot be undone`,
	"batch": `  qt batch -f plan.json
  echo '[{"op":"create","ref":"$a","title":"Token store"},{"op":"create","title":"Session API","depends_on":["$a"]}]' | qt batch -f -`,
	"watch": `  qt watch                             # everything, until interrupted
  qt watch --ids T-12 --until T-12:done --timeout 14m
  qt watch -l area:api --types ticket,comment.added
  qt watch --once --timeout 14m        # one event, then the cursor to resume from
  qt watch --ids T-12 --types comment.outcome --once   # wait for a stage's outcome comment`,
	"export": `  qt export -o board.jsonl             # the whole workspace, every field
  qt export --project AUTH -s todo,in_progress --format csv -o open.csv`,
	"import": `  qt export --project T -o board.jsonl && qt --global import board.jsonl --project T --dry-run
  qt import board.jsonl --project T --map-user brendan=bstennett --map-status triage=backlog`,
	"comment add": `  qt comment T-12 "Root cause is the stale cookie; fixing it in the session store"
  qt comment "Plan approved"           # on the ticket this branch is named after
  qt comment T-12 --outcome passed "Implemented in 3 commits; make test 812 ok"   # a stage's result
  qt comment T-12 --body-file - < plan.md   # long Markdown from a file (- for stdin)`,
	"attachment add": `  qt attachment add T-12 screenshot.png
  qt attachment add T-12 - --name test.log < test.log`,
	"project add": `  qt project add AUTH "Authentication"   # tickets become AUTH-1, AUTH-2, ...`,
	"member add":  `  qt member add anna`,
	"member rm":   `  qt member rm anna --to bob           # reassign her open tickets to bob`,
	"audit": `  qt audit --since 24h
  qt audit --action token.minted,token.revoked --actor anna`,
	"label ls":  `  qt label ls`,
	"status ls": `  qt status ls`,
	"init": `  qt init                              # a local board next to this repo
  qt init --prefix AUTH --name Auth -y`,
	"ui": `  qt ui                                # opens the local board in the browser
  qt ui --addr 127.0.0.1:7070 --no-open`,
	"auth login": `  qt auth login --url https://cutie.example.com
  qt auth login --url https://cutie.example.com --token-stdin < token.txt`,
	"config set project": `  qt config set project AUTH           # for a repo that uses a server, not a local board`,
	"mcp setup": `  qt mcp setup claude                  # this repo's board, or sign in to a server first
  qt mcp setup claude codex opencode --scope project   # entries a team can commit
  qt mcp setup --dry-run`,
	"serve": `  qt serve                             # :8080, data in ./data
  qt serve --addr :8080 --data /var/lib/cutie --backup-dir /var/lib/cutie/backups
  qt serve --oidc-issuer https://accounts.example.com --oidc-client-id cutie --oidc-name Example
                                       # with CUTIE_OIDC_CLIENT_SECRET set`,
	"admin workspace add": `  qt admin workspace add acme`,
	"admin token add": `  qt admin token add acme anna --scope write    # printed once
  qt admin token add acme root --scope admin
  qt admin token add acme anna --name fizz      # anna's agent "fizz"`,
	"admin token rotate": `  qt admin token ls acme
  qt admin token rotate acme 4b8901216809`,
	"admin invite add": `  qt admin invite add acme anna@example.com --scope admin`,
	"admin backup":     `  qt admin backup acme ./acme-before-upgrade.db`,
	"admin verify": `  qt admin verify acme
  qt admin verify --db ./acme-before-upgrade.db`,
}

// applyExamples sets each command's Example from examples. A key that names
// no command is a bug in the table, so it panics (and the test catches it).
func applyExamples(root *cobra.Command) {
	for path, ex := range examples {
		c, _, err := root.Find(strings.Fields(path))
		if err != nil || c == root || c.CommandPath() != "qt "+path {
			panic(fmt.Sprintf("examples: no command %q", path))
		}
		if c.Example == "" {
			c.Example = ex
		}
	}
}
