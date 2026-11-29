package mcpsetup

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
)

// opencodeClient is OpenCode, configured through opencode mcp add.
type opencodeClient struct{}

func (opencodeClient) name() string  { return "opencode" }
func (opencodeClient) label() string { return "OpenCode" }

func (c opencodeClient) plan(s Spot) (*Target, error) {
	t := &Target{client: c, scope: s.Scope, dir: s.Root}
	var err error
	e := struct {
		Type        string            `json:"type"`
		Command     []string          `json:"command"`
		Environment map[string]string `json:"environment,omitempty"`
	}{"local", s.Command, s.Env}
	t.want, _ = json.Marshal(e)
	if t.scope != "user" {
		// OpenCode has no private per-repo scope: a local entry is the
		// project one, in the repo.
		t.file = opencodeFile(s.Root)
		if base := filepath.Base(t.file); t.scope == "local" && !gitTracked(s.Root, base) {
			if s.Main != "" {
				t.notes = append(t.notes, fmt.Sprintf("OpenCode has no private per-repo entry, so this one is %s in the repo: new worktrees get it once it's committed (or run qt mcp setup in each)", base))
			}
		}
		t.scope = "project"
		// The board's skills load only with this flag on (off in release
		// builds for now). The repo's config is the team's to commit, so
		// setup turns it on there; a user's global config is never
		// edited — that opt-in is the user's own (README says how).
		t.flag = &flagEdit{
			path: []string{"experimental", "mcp_skills"},
			name: "experimental.mcp_skills",
			on:   "loads the board's skills",
			off:  "the board's skills stay off until you turn it on",
			want: true,
		}
		if t.old, err = readEntry(t.file, "mcp", "servers", serverName); err != nil {
			return t, err
		}
		return t, t.readFlag()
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
	if t.old, err = readEntry(t.file, "mcp", "servers", serverName); err != nil {
		return t, err
	}
	// OpenCode reads opencode.jsonc after opencode.json, so its keys win.
	if jc := filepath.Join(dir, "opencode.jsonc"); jc != t.file {
		if e, _ := readEntry(jc, "mcp", "servers", serverName); e != nil {
			t.notes = append(t.notes, fmt.Sprintf("%s also has a quick-ticket and is read after %s, so it wins: remove it there", jc, filepath.Base(t.file)))
		}
	}
	if p := opencodeFile(s.Root); p != t.file {
		if e, _ := readEntry(p, "mcp", "servers", serverName); e != nil {
			t.notes = append(t.notes, fmt.Sprintf("%s has a project quick-ticket, which wins in this repo", p))
		}
	}
	// No flag at user scope: the user's global config is never edited,
	// read or spoken about (T-141 revision).
	return t, nil
}

// write sets the entry with opencode mcp add, which replaces a same-named
// entry in place.
func (opencodeClient) write(t *Target) error {
	args := []string{"mcp", "add"}
	if t.scope == "user" {
		args = append(args, "--global")
	}
	var e struct {
		Command     []string          `json:"command"`
		Environment map[string]string `json:"environment"`
	}
	json.Unmarshal(t.want, &e)
	args = append(args, serverName)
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

func (opencodeClient) afterWrite(*Target) []string { return nil }

// opencodeFile is the config file opencode mcp add writes in dir:
// opencode.json, or opencode.jsonc when that is the only one.
func opencodeFile(dir string) string {
	j := filepath.Join(dir, "opencode.json")
	if jc := filepath.Join(dir, "opencode.jsonc"); !isFile(j) && isFile(jc) {
		return jc
	}
	return j
}

// isFile reports whether path is a regular file.
func isFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

// gitTracked reports whether git tracks name in the repo at dir.
func gitTracked(dir, name string) bool {
	return exec.Command("git", "-C", dir, "ls-files", "--error-unmatch", "--", name).Run() == nil
}
