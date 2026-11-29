// Package cisetup wires post-merge ticket completion into a repo's CI (qt
// ci setup): the trust policy a job's OIDC token must match, the CI files
// that run qt done --merged, and the CI variable left for the user. Each
// provider is an adapter in its own file, listed in providers.
//
// Every generated text with values in it (files, snippets, printed
// commands) is a template in templates/, filled by render.
package cisetup

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/brendanstennett/quick-ticket/internal/control"
	"github.com/brendanstennett/quick-ticket/internal/textdiff"
)

// The templates are filled by render, a strings.Replacer over named
// placeholders, not by text/template: executing a text/template (or
// html/template) calls methods by name through reflection, which stops the
// linker dropping unused methods anywhere in the binary. That cost qt about
// 8 MB stripped (+38%), and cmd/qt's TestNoTemplatePackages keeps it out.
//
// A templates/*.tmpl file holds sections, {%define name%}…{%end%}; the
// newline right after the define tag isn't part of the text, and anything
// outside a section is a comment. In a section, {%key%} is the value for
// key and {%key|f%} that value through a filter: sh (one shell word), yaml
// (a double-quoted scalar) or ghs (a GitHub expression string). Delimiters
// {% %} leave GitLab's $[[ ]], GitHub's ${{ }} and YAML's << alone. Values
// are never scanned for placeholders. A placeholder with no value, a value
// with no placeholder and a malformed tag are errors.

//go:embed templates/*.tmpl
var tmplFS embed.FS

var (
	sectionTag     = regexp.MustCompile(`(?s)\{%define ([a-z-]+)%\}\n?(.*?)\{%end%\}`)
	placeholderTag = regexp.MustCompile(`\{%([a-z_]+)(?:\|([a-z]+))?%\}`)
	filters        = map[string]func(string) string{"sh": shellQuote, "yaml": yamlQuote, "ghs": githubString}
	tmpls          = loadTemplates()
)

// loadTemplates reads every section of templates/*.tmpl, by name.
func loadTemplates() map[string]string {
	m := map[string]string{}
	files, err := fs.Glob(tmplFS, "templates/*.tmpl")
	if err != nil {
		panic(err)
	}
	for _, f := range files {
		b, err := tmplFS.ReadFile(f)
		if err != nil {
			panic(err)
		}
		for _, s := range sectionTag.FindAllStringSubmatch(string(b), -1) {
			if _, dup := m[s[1]]; dup {
				panic(fmt.Sprintf("cisetup: template %s defined twice", s[1]))
			}
			m[s[1]] = s[2]
		}
	}
	return m
}

// vals are a template's placeholder values, by key.
type vals map[string]string

// render fills the named template with v.
func render(name string, v vals) (string, error) {
	t, ok := tmpls[name]
	if !ok {
		return "", fmt.Errorf("no template %s", name)
	}
	if strings.Contains(placeholderTag.ReplaceAllString(t, ""), "{%") {
		return "", fmt.Errorf("template %s: a malformed {%% %%} tag", name)
	}
	used := map[string]bool{}
	var pairs []string
	for _, m := range placeholderTag.FindAllStringSubmatch(t, -1) {
		tag, key, filter := m[0], m[1], m[2]
		val, ok := v[key]
		if !ok {
			return "", fmt.Errorf("template %s: no value for %s", name, tag)
		}
		used[key] = true
		if filter != "" {
			f, ok := filters[filter]
			if !ok {
				return "", fmt.Errorf("template %s: unknown filter in %s", name, tag)
			}
			val = f(val)
		}
		pairs = append(pairs, tag, val)
	}
	for k := range v {
		if !used[k] {
			return "", fmt.Errorf("template %s has no placeholder %s", name, k)
		}
	}
	return strings.NewReplacer(pairs...).Replace(t), nil
}

// mustRender is render for calls whose values can't fail the template.
func mustRender(name string, v vals) string {
	s, err := render(name, v)
	if err != nil {
		panic(err)
	}
	return s
}

// renderEach renders name once per vals and joins the results: a list.
func renderEach(name string, each []vals) string {
	var b strings.Builder
	for _, v := range each {
		b.WriteString(mustRender(name, v))
	}
	return b.String()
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
	for _, v := range []struct{ what, s string }{{"project path", r.Path}, {"branch", r.Branch}} {
		if strings.ContainsFunc(v.s, func(c rune) bool { return c == '*' || unicode.IsSpace(c) || unicode.IsControl(c) }) {
			return nil, fmt.Errorf("%s %q can't hold *, whitespace or control characters: the policy's subject names exactly one (* is a glob there)", v.what, v.s)
		}
	}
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
func (s *Setup) PolicyCommand() string {
	p := s.Policy
	var claims []vals
	for _, k := range slices.Sorted(maps.Keys(p.Claims)) {
		claims = append(claims, vals{"name": k, "value": p.Claims[k]})
	}
	return mustRender("policy-add", vals{"issuer": p.Issuer, "audience": p.Audience, "subject": p.Subject,
		"claims": renderEach("policy-claim", claims), "scope": p.Scope, "principal": p.Principal})
}

// OperatorStep is what the server's operator must do to allow the issuer.
func (s *Setup) OperatorStep() string { return mustRender("operator", vals{"issuer": s.Policy.Issuer}) }

// VariableLines tell the user how to set QT_SERVER_URL.
func (s *Setup) VariableLines() []string { return s.p.variable(s.Repo) }

// CommitCommand commits the files setup changed.
func (s *Setup) CommitCommand() string {
	var paths []vals
	for _, f := range s.Files {
		if f.State == Create || f.State == Update {
			paths = append(paths, vals{"path": f.Path})
		}
	}
	if len(paths) == 0 {
		return ""
	}
	return mustRender("commit", vals{"paths": renderEach("commit-path", paths)})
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
		f.Diff = textdiff.Unified(path+" (now)", path+" (qt ci setup)", string(old), string(want))
		if force {
			f.State = Update
		} else {
			f.State = Refused
			f.Note = "exists and differs from what qt ci setup writes; review the diff, then run again with --force to replace it"
		}
	}
	return f, nil
}
