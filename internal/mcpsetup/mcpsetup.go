// Package mcpsetup registers qt's MCP server with agent harnesses (qt mcp
// setup): each client is an adapter in its own file, listed in clients.
// docs/design.md (One-command MCP setup) lists what adding a client takes.
package mcpsetup

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/cutie-hq/cutie/internal/textdiff"
)

// serverName is the one name qt's MCP server goes by in every client config.
// A repo's entry uses it too, so it overrides the user one: under two
// names both would load and every tool would appear twice.
const serverName = "cutie"

// adapter is an agent harness setup can register with.
type adapter interface {
	// name is the client's CLI on PATH, and its setup argument.
	name() string
	// label is the client's name for people, e.g. "Claude Code".
	label() string
	// plan finds where the entry goes, what is there now, and same-named
	// entries elsewhere that win here.
	plan(s Spot) (*Target, error)
	// write sets t.want through the client's own CLI.
	write(t *Target) error
	// afterWrite is lines to print after a real (not dry-run) write.
	afterWrite(t *Target) []string
}

// clients is the registry, in the order setup runs them.
var clients = []adapter{claudeClient{}, opencodeClient{}, codexClient{}}

// Spot is what every client plans from.
type Spot struct {
	Scope   string            // the entry asked for: local, project or user
	Root    string            // the repo's top level, else WD
	WD      string            // the working directory
	Main    string            // the repo's main checkout; "" outside git
	Command []string          // what the entry runs: qt mcp [--as N]
	Env     map[string]string // its -e variables
}

// Names is every supported client's name.
func Names() []string {
	names := make([]string, len(clients))
	for i, c := range clients {
		names[i] = c.name()
	}
	return names
}

// Plan resolves the clients named (none: every supported one on PATH) and
// plans each one's target for s.
func Plan(names []string, s Spot) ([]*Target, error) {
	cs, err := pick(names)
	if err != nil {
		return nil, err
	}
	var ts []*Target
	for _, c := range cs {
		t, err := c.plan(s)
		if err != nil {
			return nil, err
		}
		ts = append(ts, t)
	}
	return ts, nil
}

// pick resolves the clients named, or every supported one on PATH.
func pick(args []string) ([]adapter, error) {
	names := Names()
	if len(args) == 0 {
		var found []adapter
		for _, c := range clients {
			if _, err := exec.LookPath(c.name()); err == nil {
				found = append(found, c)
			}
		}
		if len(found) == 0 {
			return nil, fmt.Errorf("no supported MCP client on PATH (%s)", strings.Join(names, ", "))
		}
		return found, nil
	}
	var out []adapter
	for _, a := range args {
		i := slices.IndexFunc(clients, func(c adapter) bool { return c.name() == a })
		if i < 0 {
			return nil, fmt.Errorf("unknown client %q: want %s", a, strings.Join(names, " or "))
		}
		if _, err := exec.LookPath(a); err != nil {
			return nil, fmt.Errorf("%s isn't on PATH: install %s first", a, clients[i].label())
		}
		if !slices.ContainsFunc(out, func(c adapter) bool { return c.name() == a }) {
			out = append(out, clients[i])
		}
	}
	return out, nil
}

// Target is one client config setup writes.
type Target struct {
	client adapter
	scope  string // the client's scope: "user", "local" or "project"
	file   string // where the entry is read from
	dir    string // working directory for the client's CLI
	old    json.RawMessage
	want   json.RawMessage
	notes  []string // same-named entries elsewhere that win here
	// flag is a config flag setup also turns on in the same file as the
	// entry (OpenCode's experimental.mcp_skills, at project scope only),
	// or nil when there is none.
	flag *flagEdit
}

// flagEdit is a boolean config key setup turns on beside the entry: what
// it is, what the file says now, and what it should be.
type flagEdit struct {
	path []string // the key's nested path in the config file
	name string   // how setup shows it, e.g. experimental.mcp_skills
	on   string   // what turning it on does, for setup's output
	off  string   // what leaving it off means, for setup's output
	old  *bool    // nil: not set in the file; else the value there
	want bool
}

// PreviousURL is the server an existing cutie entry points at
// (https://host/mcp → https://host), the default when signing in.
func PreviousURL(ts []*Target) string {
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

// Apply writes the entry (unless dryRun) and says what changed.
func (t *Target) Apply(out io.Writer, dryRun bool) error {
	where := fmt.Sprintf("%s (%s, %s)", t.client.label(), t.scope, t.file)
	var verb, change string
	switch {
	case t.old != nil && sameJSON(t.old, t.want):
		fmt.Fprintf(out, "%s: cutie is already set up\n", where)
		if err := t.applyFlag(out, dryRun); err != nil {
			return err
		}
		t.printNotes(out)
		return nil
	case t.old == nil:
		verb, change = "added", indent(prettyEntry(t.want))
	default:
		verb, change = "replaced", textdiff.Unified("before", "after", prettyEntry(t.old), prettyEntry(t.want))
	}
	if dryRun {
		verb = "would have " + verb
	} else if err := t.client.write(t); err != nil {
		return fmt.Errorf("%s (%s): %w", t.client.label(), t.scope, err)
	}
	fmt.Fprintf(out, "%s: %s cutie\n%s", where, verb, change)
	if err := t.applyFlag(out, dryRun); err != nil {
		return err
	}
	t.printNotes(out)
	if dryRun {
		return nil
	}
	for _, l := range t.client.afterWrite(t) {
		fmt.Fprintln(out, l)
	}
	fmt.Fprintf(out, "Start a new %s session to load it.\n", t.client.label())
	return nil
}

// applyFlag sets the client's config flag after the entry's own write (a
// dry run only says so). One already on is left untouched and unspoken;
// one explicitly off is the user's choice and stays, with a line saying
// what that means.
func (t *Target) applyFlag(out io.Writer, dryRun bool) error {
	f := t.flag
	if f == nil || (f.old != nil && *f.old == f.want) {
		return nil
	}
	if f.old != nil {
		fmt.Fprintf(out, "%s is %v in %s: leaving it — %s\n", f.name, *f.old, t.file, f.off)
		return nil
	}
	if !dryRun {
		if err := setJSONBool(t.file, f.path, f.want); err != nil {
			return fmt.Errorf("%s (%s): %w", t.client.label(), t.scope, err)
		}
	}
	verb := "set"
	if dryRun {
		verb = "would set"
	}
	fmt.Fprintf(out, "%s (%s, %s): %s %s: %v (%s)\n", t.client.label(), t.scope, t.file, verb, f.name, f.want, f.on)
	return nil
}

// readFlag reads the flag's current value from t.file into t.flag.
func (t *Target) readFlag() error {
	if t.flag == nil {
		return nil
	}
	v, err := readJSONBool(t.file, t.flag.path...)
	if err != nil {
		return err
	}
	t.flag.old = v
	return nil
}

func (t *Target) printNotes(out io.Writer) {
	for _, n := range t.notes {
		fmt.Fprintf(out, "Note: %s\n", n)
	}
}

// runClient runs a client's CLI in dir.
func runClient(dir, name string, args ...string) error {
	return runClientEnv(dir, nil, name, args...)
}

// runClientEnv runs a client's CLI in dir with env added to this
// process's environment.
func runClientEnv(dir string, env []string, name string, args ...string) error {
	c := exec.Command(name, args...)
	c.Dir = dir
	if env != nil {
		c.Env = append(os.Environ(), env...)
	}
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
