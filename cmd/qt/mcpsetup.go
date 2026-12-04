package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cutie-hq/cutie/internal/client"
	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/mcpsetup"
)

func mcpSetupCmd() *cobra.Command {
	var dryRun, noBrowser bool
	var srvURL, scope string
	var envs []string
	cmd := &cobra.Command{
		Use:   "setup [" + strings.Join(mcpsetup.Names(), "|") + "]...",
		Short: "Register qt mcp as the cutie MCP server in Claude Code, OpenCode or Codex, signing in first if needed",
		Long: `Registers a cutie MCP server that runs qt mcp, in each client named
(default: every supported client on PATH).

In a repo with a local board (qt init) it writes this repo's entry: Claude
Code's local scope (private to you, and seen from the repo's worktrees too),
OpenCode's opencode.json and Codex's .codex/config.toml in the repo. No
sign-in is needed.

Anywhere else it signs in first (qt auth login, through the browser, which
asks for the server's URL) unless there is a working login, then writes the
user-level entry, which serves every repo: qt mcp finds the board per
directory, as every qt command does. One sign-in serves the CLI and MCP.

--scope local|project|user picks the entry instead: project is .mcp.json,
opencode.json and .codex/config.toml, for a team to commit. A repo's entry uses the same name
as the user one, so it overrides it there; --as and --env set what this
repo needs.

Claude Code is configured through claude mcp, OpenCode through opencode mcp
add, Codex through codex mcp (a repo's entry with CODEX_HOME set to its
.codex; Codex reads it only in a project it trusts). An existing cutie entry (e.g. a URL with a pasted token) is
replaced, and the change shown with tokens masked; --dry-run only shows it.
Entries with other names are never touched. For OpenCode, a repo's setup
also turns on the mcp_skills experiment (experimental.mcp_skills: true in
the repo's opencode.json), so release builds load the board's skills; one
set to false yourself is left alone, with a line saying so. A user-level
setup never edits the global opencode config: until the flag goes GA, set
experimental.mcp_skills yourself to load the board's skills.`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if asFlag != "" {
				if err := control.ValidPrincipal(asFlag); err != nil {
					return fmt.Errorf("--as %q: use 1-64 of a-z 0-9 - _ ., not me, - or system", asFlag)
				}
			}
			env := map[string]string{}
			for _, e := range envs {
				k, v, ok := strings.Cut(e, "=")
				if !ok || !envNameRE.MatchString(k) {
					return fmt.Errorf("--env %q: want KEY=VALUE, KEY of A-Z a-z 0-9 _ (not starting with a digit)", e)
				}
				env[k] = v
			}
			db, hosted, err := boardHere(env)
			if err != nil {
				return err
			}
			switch scope {
			case "":
				// A local board gets this repo's entry: a user entry would
				// start, and fail, in every repo without one.
				scope = "user"
				if db != "" || asFlag != "" || len(envs) > 0 {
					scope = "local"
				}
			case "local", "project", "user":
			default:
				return fmt.Errorf("--scope %q: want local, project or user", scope)
			}
			if scope == "user" && (asFlag != "" || len(envs) > 0) {
				return errors.New("--as and --env go in a repo's entry (--scope local or project): the user entry stays plain qt mcp, for every repo")
			}
			wd, err := os.Getwd()
			if err != nil {
				return err
			}
			root, checkout := wd, ""
			if r, ok := repoAt(wd); ok {
				root, checkout = r.top, r.mainCheckout()
			}
			qt := qtCommand()
			command := []string{qt, "mcp"}
			if asFlag != "" {
				command = append(command, "--as", asFlag)
			}
			targets, err := mcpsetup.Plan(args, mcpsetup.Spot{Scope: scope, Root: root, WD: wd, Main: checkout, Command: command, Env: env})
			if err != nil {
				return err
			}
			if err := ensureLogin(cmd, db, hosted, srvURL, mcpsetup.PreviousURL(targets), dryRun, noBrowser); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			var failed error
			for _, t := range targets {
				if err := t.Apply(out, dryRun); err != nil {
					failed = errors.Join(failed, err)
				}
			}
			if qt != "qt" {
				fmt.Fprintf(out, "(qt on PATH isn't this binary, so the entry runs %s)\n", qt)
			}
			return failed
		},
	}
	f := cmd.Flags()
	f.StringVar(&scope, "scope", "", "the entry to write: local (this repo, private), project (.mcp.json / opencode.json / .codex/config.toml) or user (every repo); default local with a local board here, else user")
	f.StringArrayVarP(&envs, "env", "e", nil, "in a repo's entry: an environment variable for qt mcp, KEY=VALUE (repeatable)")
	f.BoolVar(&dryRun, "dry-run", false, "show the change without signing in or writing anything")
	f.StringVar(&srvURL, "url", "", "server to sign in to when there is no login, e.g. https://cutie.example.com")
	f.BoolVar(&noBrowser, "no-browser", false, "print the sign-in link without opening a browser")
	return cmd
}

// qtCommand is how a client should run this qt: plain "qt" when that finds
// this binary on PATH, else its absolute path.
func qtCommand() string {
	exe, err := os.Executable()
	if err != nil {
		return "qt"
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	if p, err := exec.LookPath("qt"); err == nil {
		if r, err := filepath.EvalSymlinks(p); err == nil && r == exe {
			return "qt"
		}
	}
	return exe
}

// boardHere is what qt mcp would use here, with env (its -e variables)
// over this process's: a local board's db, or hosted when CUTIE_URL and
// CUTIE_TOKEN are both set. Neither means the global login.
func boardHere(env map[string]string) (db string, hosted bool, err error) {
	get := func(k string) string {
		if v, ok := env[k]; ok {
			return v
		}
		return os.Getenv(k)
	}
	switch {
	case get("CUTIE_DB") != "":
		return get("CUTIE_DB"), false, nil
	case get("CUTIE_URL") != "" && get("CUTIE_TOKEN") != "":
		return "", true, nil
	}
	db, _, err = findLocalDB()
	return db, false, err
}

// ensureLogin signs in (qt auth login) unless qt mcp has a board without
// one here (boardHere) or a login the server accepts.
func ensureLogin(cmd *cobra.Command, db string, hosted bool, srvURL, prevURL string, dryRun, noBrowser bool) error {
	out, errw := cmd.OutOrStdout(), cmd.ErrOrStderr()
	if hosted {
		return nil
	}
	if db != "" {
		fmt.Fprintf(out, "Local board %s: no sign-in needed\n", db)
		return nil
	}
	g, err := loadGlobal()
	if err != nil {
		return err
	}
	if l := g.login(); l != nil {
		var who me
		err := client.New(l.URL, l.Token).Do(cmd.Context(), "GET", "/v1/me", nil, &who)
		if err == nil {
			fmt.Fprintf(out, "Signed in to %s as %s\n", l.URL, who.Principal)
			return nil
		}
		if client.Code(err) != "unauthorized" {
			fmt.Fprintf(errw, "qt: couldn't check the login at %s (%v); setting up anyway\n", l.URL, err)
			return nil
		}
		fmt.Fprintf(errw, "The saved login for %s no longer works; signing in again.\n", l.URL)
		if prevURL == "" {
			prevURL = l.URL
		}
	}
	if srvURL == "" {
		srvURL = prevURL
	}
	if dryRun {
		if srvURL == "" {
			srvURL = "a server (--url)"
		}
		fmt.Fprintf(out, "Would sign in to %s\n", srvURL)
		return nil
	}
	login := authLoginCmd()
	login.SetIn(cmd.InOrStdin())
	login.SetOut(out)
	login.SetErr(errw)
	login.SetContext(cmd.Context())
	if srvURL != "" {
		login.Flags().Set("url", srvURL)
	}
	if noBrowser {
		login.Flags().Set("no-browser", "true")
	}
	if err := login.RunE(login, nil); err != nil {
		return fmt.Errorf("signing in: %w (sign in with qt auth login, then run qt mcp setup again)", err)
	}
	return nil
}

// envNameRE is an environment variable name. It also keeps a -e key from
// reading as a flag to opencode mcp add.
var envNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
