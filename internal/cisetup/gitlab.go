package cisetup

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/brendanstennett/quick-ticket/internal/skills"
	"github.com/brendanstennett/quick-ticket/templates"
)

// gitlab vendors templates/qt.yml as .gitlab/ci/qt.yml and includes it
// from .gitlab-ci.yml. A component include would have to live on the
// same GitLab instance as the project, so a copy is what works anywhere.
type gitlab struct{}

const (
	gitlabComponent = ".gitlab/ci/qt.yml"
	gitlabCI        = ".gitlab-ci.yml"
)

func (gitlab) name() string  { return "gitlab" }
func (gitlab) label() string { return "GitLab" }

func (gitlab) check(r Repo) error {
	if r.Host == "github.com" {
		return errors.New("the remote is on github.com: use qt ci setup github")
	}
	return nil
}

// issuer is gitlab.com's, or https://<host> for a self-hosted GitLab.
func (gitlab) issuer(r Repo) string {
	return mustRender("gitlab-issuer", r)
}

func (g gitlab) policy(r Repo) Policy {
	return Policy{
		Issuer:    g.issuer(r),
		Audience:  r.Audience,
		Subject:   mustRender("gitlab-subject", r),
		Claims:    map[string]string{"ref_protected": "true"},
		Principal: "gitlab-ci",
	}
}

func (gitlab) files(r Repo, root string, force bool) ([]*File, error) {
	comp, err := vendored(root, gitlabComponent, templates.QtYML, force)
	if err != nil {
		return nil, err
	}
	comp.From = "templates/qt.yml"
	ci, err := gitlabInclude(root)
	if err != nil {
		return nil, err
	}
	return []*File{comp, ci}, nil
}

// glabRepo is how glab names the project: group/project on gitlab.com,
// the project's URL elsewhere.
func glabRepo(r Repo) string {
	if r.Host == "gitlab.com" {
		return r.Path
	}
	return mustRender("gitlab-url", r)
}

func (gitlab) variable(r Repo) []string {
	d := struct{ Audience, Repo string }{r.Audience, glabRepo(r)}
	return []string{mustRender("glab-variable", d), mustRender("gitlab-variable-ui", d)}
}

// splice fills gitlab-splice.
type splice struct{ Before, Sep, Insert, After string }

// includeData fills the gitlab-* templates.
type includeData struct {
	Indent string
	Local  string
}

var (
	// alreadyIncluded: the file names the vendored copy, this repo's own
	// template, or a qt component.
	alreadyIncluded = regexp.MustCompile(`(?m)(\.gitlab/ci/qt\.yml|templates/qt\.yml|/qt@\S)`)
	// includeKey is a top-level include: on its own line (a block value).
	includeKey = regexp.MustCompile(`(?m)^include:[ \t]*(#.*)?$`)
	// includeInline is a top-level include: with a value on the same line.
	includeInline = regexp.MustCompile(`(?m)^include:[ \t]*[^\s#]`)
	// listItem is a block sequence entry and its indent.
	listItem = regexp.MustCompile(`^([ \t]*)- `)
)

// gitlabInclude plans .gitlab-ci.yml: create a minimal one, leave one that
// already includes qt, or add the include without touching the rest:
// under an existing block-list include:, else appended at the end.
func gitlabInclude(root string) (*File, error) {
	f := &File{Path: gitlabCI, abs: filepath.Join(root, gitlabCI)}
	old, err := os.ReadFile(f.abs)
	if errors.Is(err, os.ErrNotExist) {
		f.State = Create
		f.New = []byte(mustRender("gitlab-minimal", includeData{Indent: "  ", Local: gitlabComponent}))
		return f, nil
	} else if err != nil {
		return nil, err
	}
	f.Old = old
	s := string(old)
	if alreadyIncluded.MatchString(s) {
		f.State, f.Note = Same, "already includes qt"
		return f, nil
	}
	snippet := mustRender("gitlab-block", includeData{Indent: "  ", Local: gitlabComponent})
	refuse := func(why string) (*File, error) {
		f.State = Refused
		f.Note = mustRender("gitlab-refusal", struct{ Why, Snippet string }{why, snippet})
		return f, nil
	}
	var out string
	switch {
	case includeInline.MatchString(s):
		return refuse("its include: is a single value or a flow list, which qt ci setup won't rewrite")
	case includeKey.MatchString(s):
		loc := includeKey.FindStringIndex(s)
		head, rest := s[:loc[1]], s[loc[1]:]
		rest = strings.TrimPrefix(rest, "\n")
		indent, ok := firstItemIndent(rest)
		if !ok {
			return refuse("its include: isn't a list, which qt ci setup won't rewrite")
		}
		item := mustRender("gitlab-item", includeData{Indent: indent, Local: gitlabComponent})
		out = mustRender("gitlab-splice", splice{Before: head, Sep: "\n", Insert: item, After: rest})
	default:
		// A blank line between the file and the block.
		var sep string
		switch {
		case s == "":
		case strings.HasSuffix(s, "\n"):
			sep = "\n"
		default:
			sep = "\n\n"
		}
		out = mustRender("gitlab-splice", splice{Before: s, Sep: sep, Insert: snippet})
	}
	f.State, f.New = Update, []byte(out)
	f.Diff = skills.Unified(gitlabCI+" (now)", gitlabCI+" (qt ci setup)", string(old), out)
	return f, nil
}

// firstItemIndent is the indent of the block sequence that starts body
// (blank and comment lines skipped), or false if body doesn't start with
// one.
func firstItemIndent(body string) (string, bool) {
	for line := range strings.SplitSeq(body, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		m := listItem.FindStringSubmatch(line)
		if m == nil {
			return "", false
		}
		return m[1], true
	}
	return "", false
}
