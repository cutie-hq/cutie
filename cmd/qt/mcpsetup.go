package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/brendanstennett/quick-ticket/internal/client"
	"github.com/brendanstennett/quick-ticket/internal/control"
	"github.com/brendanstennett/quick-ticket/internal/skills"
)

// mcpName is the one name qt's MCP server goes by in every client config.
// A repo's entry uses it too, so it overrides the user one: under two
// names both would load and every tool would appear twice.
const mcpName = "quick-ticket"

// mcpClient is an agent harness qt mcp setup can register with.
type mcpClient struct{ name, label string }

var mcpClients = []mcpClient{{"claude", "Claude Code"}, {"opencode", "OpenCode"}}

func mcpSetupCmd() *cobra.Command {
	var dryRun, noBrowser bool
	var srvURL, scope string
	var envs []string
	cmd := &cobra.Command{
		Use:   "setup [claude|opencode]...",
		Short: "Register qt mcp as the quick-ticket MCP server in Claude Code or OpenCode, signing in first if needed",
		Long: `Registers a quick-ticket MCP server that runs qt mcp, in each client named
(default: every supported client on PATH).

In a repo with a local board (qt init) it writes this repo's entry: Claude
Code's local scope (private to you, and seen from the repo's worktrees too)
and OpenCode's opencode.json in the repo. No sign-in is needed.

Anywhere else it signs in first (qt auth login, through the browser, which
asks for the server's URL) unless there is a working login, then writes the
user-level entry, which serves every repo: qt mcp finds the board per
directory, as every qt command does. One sign-in serves the CLI and MCP.

--scope local|project|user picks the entry instead: project is .mcp.json
and opencode.json, for a team to commit. A repo's entry uses the same name
as the user one, so it overrides it there; --as and --env set what this
repo needs.

Claude Code is configured through claude mcp, OpenCode through opencode mcp
add. An existing quick-ticket entry (e.g. a URL with a pasted token) is
replaced, and the change shown with tokens masked; --dry-run only shows it.
Entries with other names are never touched.`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if asFlag != "" {
				if err := control.ValidName(asFlag); err != nil {
					return fmt.Errorf("--as %q: use 1-64 of a-z 0-9 - _ .", asFlag)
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
			clients, err := pickClients(args)
			if err != nil {
				return err
			}
			wd, err := os.Getwd()
			if err != nil {
				return err
			}
			root := wd
			if r, ok := repoAt(wd); ok {
				root = r.top
			}
			qt := qtCommand()
			qtArgs := []string{"mcp"}
			if asFlag != "" {
				qtArgs = append(qtArgs, "--as", asFlag)
			}
			var targets []*mcpTarget
			for _, c := range clients {
				t, err := planTarget(c, scope, root, wd, append([]string{qt}, qtArgs...), env)
				if err != nil {
					return err
				}
				targets = append(targets, t)
			}
			if err := ensureLogin(cmd, db, hosted, srvURL, previousURL(targets), dryRun, noBrowser); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			var failed error
			for _, t := range targets {
				if err := t.apply(out, dryRun); err != nil {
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
	f.StringVar(&scope, "scope", "", "the entry to write: local (this repo, private), project (.mcp.json / opencode.json) or user (every repo); default local with a local board here, else user")
	f.StringArrayVarP(&envs, "env", "e", nil, "in a repo's entry: an environment variable for qt mcp, KEY=VALUE (repeatable)")
	f.BoolVar(&dryRun, "dry-run", false, "show the change without signing in or writing anything")
	f.StringVar(&srvURL, "url", "", "server to sign in to when there is no login, e.g. https://qt.example.com")
	f.BoolVar(&noBrowser, "no-browser", false, "print the sign-in link without opening a browser")
	return cmd
}

// pickClients resolves the clients named, or every supported one on PATH.
func pickClients(args []string) ([]mcpClient, error) {
	names := make([]string, len(mcpClients))
	for i, c := range mcpClients {
		names[i] = c.name
	}
	if len(args) == 0 {
		var found []mcpClient
		for _, c := range mcpClients {
			if _, err := exec.LookPath(c.name); err == nil {
				found = append(found, c)
			}
		}
		if len(found) == 0 {
			return nil, fmt.Errorf("no supported MCP client on PATH (%s)", strings.Join(names, ", "))
		}
		return found, nil
	}
	var out []mcpClient
	for _, a := range args {
		i := slices.IndexFunc(mcpClients, func(c mcpClient) bool { return c.name == a })
		if i < 0 {
			return nil, fmt.Errorf("unknown client %q: want %s", a, strings.Join(names, " or "))
		}
		if _, err := exec.LookPath(a); err != nil {
			return nil, fmt.Errorf("%s isn't on PATH: install %s first", a, mcpClients[i].label)
		}
		if !slices.Contains(out, mcpClients[i]) {
			out = append(out, mcpClients[i])
		}
	}
	return out, nil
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

// mcpTarget is one client config qt mcp setup writes.
type mcpTarget struct {
	client mcpClient
	scope  string // the client's scope: "user", "local" or "project"
	file   string // where the entry is read from
	dir    string // working directory for the client's CLI
	old    json.RawMessage
	want   json.RawMessage
	notes  []string // same-named entries elsewhere that win here
}

func planTarget(c mcpClient, scope, root, wd string, command []string, env map[string]string) (*mcpTarget, error) {
	t := &mcpTarget{client: c, scope: scope, dir: root}
	var err error
	switch c.name {
	case "claude":
		e := struct {
			Type    string            `json:"type"`
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env,omitempty"`
		}{"stdio", command[0], command[1:], env}
		t.want, _ = json.Marshal(e)
		projFile := filepath.Join(root, ".mcp.json")
		t.file = claudeConfigFile()
		key := claudeProjectKey(wd)
		// Claude Code's precedence is local > project > user.
		localWins := func() {
			if e, _ := readEntry(t.file, "projects", key, "mcpServers", mcpName); e != nil {
				t.notes = append(t.notes, fmt.Sprintf("a local-scope quick-ticket wins in this repo (claude mcp remove --scope local %s, run here, drops it)", mcpName))
			}
		}
		switch t.scope {
		case "local":
			t.old, err = readEntry(t.file, "projects", key, "mcpServers", mcpName)
		case "project":
			localWins()
			t.file = projFile
			t.old, err = readEntry(t.file, "mcpServers", mcpName)
		default:
			if t.old, err = readEntry(t.file, "mcpServers", mcpName); err != nil {
				break
			}
			localWins()
			if e, _ := readEntry(projFile, "mcpServers", mcpName); e != nil {
				t.notes = append(t.notes, fmt.Sprintf("%s has a project quick-ticket, which wins in this repo", projFile))
			}
		}
	case "opencode":
		e := struct {
			Type        string            `json:"type"`
			Command     []string          `json:"command"`
			Environment map[string]string `json:"environment,omitempty"`
		}{"local", command, env}
		t.want, _ = json.Marshal(e)
		if t.scope != "user" {
			// OpenCode has no private per-repo scope: a local entry is the
			// project one, in the repo.
			t.file = opencodeFile(root)
			if name := filepath.Base(t.file); t.scope == "local" && !gitTracked(root, name) {
				if _, ok := repoAt(root); ok {
					t.notes = append(t.notes, fmt.Sprintf("OpenCode has no private per-repo entry, so this one is %s in the repo: new worktrees get it once it's committed (or run qt mcp setup in each)", name))
				}
			}
			t.scope = "project"
			t.old, err = readEntry(t.file, "mcp", "servers", mcpName)
			break
		}
		dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "opencode")
		if os.Getenv("XDG_CONFIG_HOME") == "" {
			home, herr := os.UserHomeDir()
			if herr != nil {
				return nil, herr
			}
			dir = filepath.Join(home, ".config", "opencode")
		}
		t.file = opencodeFile(dir)
		if t.old, err = readEntry(t.file, "mcp", "servers", mcpName); err != nil {
			break
		}
		// OpenCode reads opencode.jsonc after opencode.json, so its keys win.
		if jc := filepath.Join(dir, "opencode.jsonc"); jc != t.file {
			if e, _ := readEntry(jc, "mcp", "servers", mcpName); e != nil {
				t.notes = append(t.notes, fmt.Sprintf("%s also has a quick-ticket and is read after %s, so it wins: remove it there", jc, filepath.Base(t.file)))
			}
		}
		if p := opencodeFile(root); p != t.file {
			if e, _ := readEntry(p, "mcp", "servers", mcpName); e != nil {
				t.notes = append(t.notes, fmt.Sprintf("%s has a project quick-ticket, which wins in this repo", p))
			}
		}
	}
	return t, err
}

// claudeProjectKey is the directory Claude Code files a local-scope entry
// under: the repo's main checkout, so its worktrees share the entry, else
// the directory itself.
func claudeProjectKey(wd string) string {
	d := wd
	if r, ok := repoAt(wd); ok {
		d = r.mainCheckout()
	}
	if real, err := filepath.EvalSymlinks(d); err == nil {
		d = real
	}
	return d
}

// gitTracked reports whether git tracks name in the repo at dir.
func gitTracked(dir, name string) bool {
	return exec.Command("git", "-C", dir, "ls-files", "--error-unmatch", "--", name).Run() == nil
}

// claudeConfigFile is Claude Code's user config: $CLAUDE_CONFIG_DIR/.claude.json,
// else ~/.claude.json.
func claudeConfigFile() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, ".claude.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude.json")
}

// opencodeFile is the config file opencode mcp add writes in dir:
// opencode.json, or opencode.jsonc when that is the only one.
func opencodeFile(dir string) string {
	j := filepath.Join(dir, "opencode.json")
	if jc := filepath.Join(dir, "opencode.jsonc"); !isFile(j) && isFile(jc) {
		return jc
	}
	return j
}

// readEntry is the value at path in a JSON (or JSONC) file; nil when the
// file or the path is absent.
func readEntry(file string, path ...string) (json.RawMessage, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cur := json.RawMessage(stripJSONC(b))
	for _, k := range path {
		if len(bytes.TrimSpace(cur)) == 0 {
			return nil, nil
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(cur, &m); err != nil {
			return nil, fmt.Errorf("reading %s: %w", file, err)
		}
		v, ok := m[k]
		if !ok || string(v) == "null" {
			return nil, nil
		}
		cur = v
	}
	return cur, nil
}

// stripJSONC drops JSONC's comments and trailing commas, leaving JSON.
func stripJSONC(b []byte) []byte {
	// scan copies b, calling skip outside strings: it returns how many bytes
	// to drop at i (0 keeps b[i]).
	scan := func(b []byte, skip func(i int) int) []byte {
		out := make([]byte, 0, len(b))
		for i := 0; i < len(b); {
			if b[i] == '"' {
				j := i + 1
				for j < len(b) && b[j] != '"' {
					if b[j] == '\\' {
						j++
					}
					j++
				}
				j = min(j+1, len(b))
				out = append(out, b[i:j]...)
				i = j
				continue
			}
			if n := skip(i); n > 0 {
				i += n
				continue
			}
			out = append(out, b[i])
			i++
		}
		return out
	}
	b = scan(b, func(i int) int {
		switch {
		case bytes.HasPrefix(b[i:], []byte("//")):
			if n := bytes.IndexByte(b[i:], '\n'); n >= 0 {
				return n // keep the newline
			}
			return len(b) - i
		case bytes.HasPrefix(b[i:], []byte("/*")):
			if n := bytes.Index(b[i+2:], []byte("*/")); n >= 0 {
				return n + 4
			}
			return len(b) - i
		}
		return 0
	})
	return scan(b, func(i int) int {
		if b[i] == ',' {
			if rest := bytes.TrimLeft(b[i+1:], " \t\r\n"); len(rest) > 0 && (rest[0] == '}' || rest[0] == ']') {
				return 1
			}
		}
		return 0
	})
}

// previousURL is the server an existing quick-ticket entry points at
// (https://host/mcp → https://host), the default when signing in.
func previousURL(ts []*mcpTarget) string {
	for _, t := range ts {
		var e struct {
			URL string `json:"url"`
		}
		if json.Unmarshal(t.old, &e) == nil && strings.HasSuffix(e.URL, "/mcp") {
			return strings.TrimSuffix(e.URL, "/mcp")
		}
	}
	return ""
}

// boardHere is what qt mcp would use here, with env (its -e variables)
// over this process's: a local board's db, or hosted when QT_URL and
// QT_TOKEN are both set. Neither means the global login.
func boardHere(env map[string]string) (db string, hosted bool, err error) {
	get := func(k string) string {
		if v, ok := env[k]; ok {
			return v
		}
		return os.Getenv(k)
	}
	switch {
	case get("QT_DB") != "":
		return get("QT_DB"), false, nil
	case get("QT_URL") != "" && get("QT_TOKEN") != "":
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

// apply writes the entry (unless dryRun) and says what changed.
func (t *mcpTarget) apply(out io.Writer, dryRun bool) error {
	where := fmt.Sprintf("%s (%s, %s)", t.client.label, t.scope, t.file)
	var verb, change string
	switch {
	case t.old != nil && sameJSON(t.old, t.want):
		fmt.Fprintf(out, "%s: quick-ticket is already set up\n", where)
		t.printNotes(out)
		return nil
	case t.old == nil:
		verb, change = "added", indent(prettyEntry(t.want))
	default:
		verb, change = "replaced", skills.Unified("before", "after", prettyEntry(t.old), prettyEntry(t.want))
	}
	if dryRun {
		verb = "would have " + verb
	} else if err := t.write(); err != nil {
		return fmt.Errorf("%s (%s): %w", t.client.label, t.scope, err)
	}
	fmt.Fprintf(out, "%s: %s quick-ticket\n%s", where, verb, change)
	t.printNotes(out)
	if dryRun {
		return nil
	}
	if t.client.name == "claude" && t.scope != "user" {
		if t.scope == "project" {
			fmt.Fprintln(out, "Claude Code asks once to approve the project servers in .mcp.json: approve quick-ticket when the next session starts.")
		}
		fmt.Fprintf(out, "claude mcp list may warn that quick-ticket is defined in more than one scope: expected, the %s entry wins in this repo.\n", t.scope)
	}
	fmt.Fprintf(out, "Start a new %s session to load it.\n", t.client.label)
	return nil
}

func (t *mcpTarget) printNotes(out io.Writer) {
	for _, n := range t.notes {
		fmt.Fprintf(out, "Note: %s\n", n)
	}
}

// write sets the entry through the client's own CLI.
func (t *mcpTarget) write() error {
	if t.client.name == "opencode" {
		// opencode mcp add replaces a same-named entry in place.
		args := []string{"mcp", "add"}
		if t.scope == "user" {
			args = append(args, "--global")
		}
		var e struct {
			Command     []string          `json:"command"`
			Environment map[string]string `json:"environment"`
		}
		json.Unmarshal(t.want, &e)
		args = append(args, mcpName)
		keys := make([]string, 0, len(e.Environment))
		for k := range e.Environment {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			args = append(args, "--env", k+"="+e.Environment[k])
		}
		args = append(append(args, "--"), e.Command...)
		return runClient(t.dir, "opencode", args...)
	}
	// claude mcp add-json refuses a name that exists, so a replace is remove
	// then add, with the old entry put back if the add fails: never leave
	// the user without one. The JSON is an argument: add-json refuses stdin
	// inside a Claude Code session, where agents run this.
	add := func(entry json.RawMessage) error {
		var compact bytes.Buffer
		if err := json.Compact(&compact, entry); err != nil {
			return err
		}
		return runClient(t.dir, "claude", "mcp", "add-json", "--scope", t.scope, mcpName, compact.String())
	}
	if t.old != nil {
		if err := runClient(t.dir, "claude", "mcp", "remove", "--scope", t.scope, mcpName); err != nil {
			return err
		}
	}
	err := add(t.want)
	if err == nil || t.old == nil {
		return err
	}
	if rerr := add(t.old); rerr != nil {
		var compact bytes.Buffer
		json.Compact(&compact, t.old)
		old := tokenRE.ReplaceAllString(compact.String(), "<your token>")
		old = strings.ReplaceAll(old, "'", `'\''`)
		in := ""
		if t.scope != "user" {
			in = " (in " + t.dir + ")"
		}
		return fmt.Errorf("%w\nputting the old entry back failed too (%v); re-add it%s with:\n  claude mcp add-json --scope %s %s '%s'", err, rerr, in, t.scope, mcpName, old)
	}
	return fmt.Errorf("%w (the old entry is back as it was)", err)
}

// runClient runs a client's CLI in dir.
func runClient(dir, name string, args ...string) error {
	c := exec.Command(name, args...)
	c.Dir = dir
	out, err := c.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(maskTokens(string(out)))
		if msg != "" {
			msg = ": " + msg
		}
		return fmt.Errorf("%s %s %s: %v%s", name, args[0], args[1], err, msg)
	}
	return nil
}

var tokenRE = regexp.MustCompile(`qt_[A-Za-z0-9_-]+`)

// envNameRE is an environment variable name. It also keeps a -e key from
// reading as a flag to opencode mcp add.
var envNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// maskTokens masks every qt token in s.
func maskTokens(s string) string { return tokenRE.ReplaceAllStringFunc(s, client.MaskToken) }

func sameJSON(a, b json.RawMessage) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

// prettyEntry is an entry as indented JSON, tokens masked.
func prettyEntry(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return maskTokens(string(raw)) + "\n"
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	enc.Encode(v)
	return maskTokens(buf.String())
}

func indent(s string) string {
	return "  " + strings.ReplaceAll(strings.TrimSuffix(s, "\n"), "\n", "\n  ") + "\n"
}
