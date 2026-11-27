// Package cisetup wires post-merge ticket completion into a repo's CI (qt
// ci setup): the trust policy a job's OIDC token must match, the CI files
// that run qt done --merged, and the CI variable left for the user. Each
// provider is an adapter in its own file, listed in providers.
//
// Every generated text with values in it (files, snippets, printed
// commands) is a text/template in templates/, with {% %} delimiters so
// GitLab's $[[ ]] and GitHub's ${{ }} pass through.
package cisetup

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"text/template"

	"github.com/brendanstennett/quick-ticket/internal/control"
	"github.com/brendanstennett/quick-ticket/internal/skills"
)

//go:embed templates/*.tmpl
var tmplFS embed.FS

var tmpl = template.Must(template.New("cisetup").Delims("{%", "%}").Funcs(template.FuncMap{
	"sq":  shellQuote,
	"yq":  yamlQuote,
	"ghs": githubString,
}).ParseFS(tmplFS, "templates/*.tmpl"))

// render executes the named template.
func render(name string, data any) (string, error) {
	var b bytes.Buffer
	if err := tmpl.ExecuteTemplate(&b, name, data); err != nil {
		return "", err
	}
	return b.String(), nil
}

// mustRender is render for templates whose data can't fail them.
func mustRender(name string, data any) string {
	s, err := render(name, data)
	if err != nil {
		panic(err)
	}
	return s
}

// shellSafe is what a POSIX shell word may hold unquoted.
var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// shellQuote quotes s as one POSIX shell word.
func shellQuote(s string) string {
	if shellSafe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// yamlQuote is s as a YAML double-quoted scalar (JSON strings are valid
// YAML).
func yamlQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// githubString is s as a GitHub Actions expression string literal.
func githubString(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// Repo is what setup derives from the repo and the board.
type Repo struct {
	Host     string // the remote's host, lowercased
	Path     string // group/sub/project or owner/repo
	Branch   string // the default branch
	Audience string // the board's origin: the policy audience and QT_SERVER_URL
}

// Policy is the trust policy setup registers.
type Policy struct {
	Issuer    string
	Audience  string
	Subject   string
	Claims    map[string]string
	Scope     string
	Principal string
}

// Options are the command's flags.
type Options struct {
	Principal string // default: the provider's
	Scope     string // default write
	Force     bool   // replace vendored files that differ
}

// provider is a CI system setup can wire.
type provider interface {
	name() string
	label() string
	// check refuses a repo this provider can't serve.
	check(r Repo) error
	policy(r Repo) Policy
	// files plans the CI files under root.
	files(r Repo, root string, force bool) ([]*File, error)
	// variable is the lines telling the user how to set QT_SERVER_URL.
	variable(r Repo) []string
}

// providers is the registry.
var providers = []provider{gitlab{}, github{}}

// Names is every supported provider's name.
func Names() []string {
	names := make([]string, len(providers))
	for i, p := range providers {
		names[i] = p.name()
	}
	return names
}

// Setup is one planned qt ci setup.
type Setup struct {
	p      provider
	Repo   Repo
	Policy Policy
	Files  []*File
}

// Plan resolves the provider named and plans the policy and files for r,
// in the repo at root. Nothing is written.
func Plan(name string, r Repo, root string, o Options) (*Setup, error) {
	i := slices.IndexFunc(providers, func(p provider) bool { return p.name() == name })
	if i < 0 {
		return nil, fmt.Errorf("unknown CI provider %q: want %s", name, strings.Join(Names(), " or "))
	}
	p := providers[i]
	if err := p.check(r); err != nil {
		return nil, err
	}
	pol := p.policy(r)
	if o.Principal != "" {
		pol.Principal = o.Principal
	}
	pol.Scope = "write"
	if o.Scope != "" {
		pol.Scope = o.Scope
	}
	if pol.Scope != "read" && pol.Scope != "write" {
		return nil, fmt.Errorf("--scope %q: want read or write", o.Scope)
	}
	if err := control.ValidPrincipal(pol.Principal); err != nil {
		return nil, fmt.Errorf("--principal %q: use 1-64 of a-z 0-9 - _ ., not me, - or system", pol.Principal)
	}
	fs, err := p.files(r, root, o.Force)
	if err != nil {
		return nil, err
	}
	return &Setup{p: p, Repo: r, Policy: pol, Files: fs}, nil
}

// Label is the provider's name for people.
func (s *Setup) Label() string { return s.p.label() }

// Match finds the policy among existing that is this one (same issuer,
// audience and subject, and the same claims, scope and principal), or one
// for the same issuer, audience and subject that differs: a conflict.
func (s *Setup) Match(existing []control.CIPolicy) (same, conflict *control.CIPolicy) {
	for i := range existing {
		e := &existing[i]
		if e.Issuer != s.Policy.Issuer || e.Audience != s.Policy.Audience || e.Subject != s.Policy.Subject {
			continue
		}
		if e.Scope == s.Policy.Scope && e.Principal == s.Policy.Principal && maps.Equal(e.Claims, s.Policy.Claims) {
			return e, nil
		}
		conflict = e
	}
	return nil, conflict
}

// PolicyCommand is the qt ci policy add command that registers the
// policy, for an admin to run.
func (s *Setup) PolicyCommand() string { return mustRender("policy-add", s.Policy) }

// OperatorStep is what the server's operator must do to allow the issuer.
func (s *Setup) OperatorStep() string { return mustRender("operator", s.Policy) }

// VariableLines tell the user how to set QT_SERVER_URL.
func (s *Setup) VariableLines() []string { return s.p.variable(s.Repo) }

// CommitCommand commits the files setup changed.
func (s *Setup) CommitCommand() string {
	var paths []string
	for _, f := range s.Files {
		if f.State == Create || f.State == Update {
			paths = append(paths, f.Path)
		}
	}
	if len(paths) == 0 {
		return ""
	}
	return mustRender("commit", paths)
}

// Refused is the files that block setup: vendored copies that differ
// (without --force), or a CI file setup can't safely edit.
func (s *Setup) Refused() []*File {
	var out []*File
	for _, f := range s.Files {
		if f.State == Refused {
			out = append(out, f)
		}
	}
	return out
}

// State is what setup does to a file.
type State int

const (
	Same    State = iota // already as wanted
	Create               // absent: written
	Update               // changed: appended to, or replaced with --force
	Refused              // differs and setup won't touch it
)

// File is one CI file setup writes.
type File struct {
	Path  string // relative to the repo root, slash-separated
	abs   string
	State State
	Old   []byte // nil when absent
	New   []byte // the content to write (Create, Update)
	Note  string // why: "already includes qt", the refusal's reason
	Diff  string // Update and Refused: what changes
	From  string // a vendored copy: qt's source file it copies
}

// Write writes the file unless it is already as wanted. A refused file is
// an error.
func (f *File) Write() error {
	switch f.State {
	case Same:
		return nil
	case Refused:
		return fmt.Errorf("%s: %s", f.Path, f.Note)
	}
	mode := os.FileMode(0o644)
	if st, err := os.Stat(f.abs); err == nil {
		mode = st.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(f.abs), 0o755); err != nil {
		return err
	}
	return os.WriteFile(f.abs, f.New, mode)
}

// vendored plans a file that must equal want byte for byte: created when
// absent, refused with a diff when it differs (replaced with force).
func vendored(root, path string, want []byte, force bool) (*File, error) {
	f := &File{Path: path, abs: filepath.Join(root, filepath.FromSlash(path)), New: want}
	old, err := os.ReadFile(f.abs)
	switch {
	case errors.Is(err, os.ErrNotExist):
		f.State = Create
		return f, nil
	case err != nil:
		return nil, err
	}
	f.Old = old
	switch {
	case bytes.Equal(old, want):
		f.State = Same
	default:
		f.Diff = skills.Unified(path+" (now)", path+" (qt ci setup)", string(old), string(want))
		if force {
			f.State = Update
		} else {
			f.State = Refused
			f.Note = "exists and differs from what qt ci setup writes; review the diff, then run again with --force to replace it"
		}
	}
	return f, nil
}
