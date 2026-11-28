package cisetup

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/brendanstennett/quick-ticket/internal/textdiff"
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
	return mustRender("gitlab-issuer", vals{"host": r.Host})
}

func (g gitlab) policy(r Repo) Policy {
	return Policy{
		Issuer:    g.issuer(r),
		Audience:  r.Audience,
		Subject:   mustRender("gitlab-subject", vals{"path": r.Path, "branch": r.Branch}),
		Claims:    map[string]string{"ref_protected": "true"},
		Principal: "gitlab-ci",
	}
}

// files plans .gitlab-ci.yml, and the vendored copy unless the file
// already includes qt from somewhere else.
func (gitlab) files(r Repo, root string, force bool) ([]*File, error) {
	ci, usesCopy, err := gitlabInclude(root)
	if err != nil {
		return nil, err
	}
	if !usesCopy {
		return []*File{ci}, nil
	}
	comp, err := vendored(root, gitlabComponent, templates.QtYML, force)
	if err != nil {
		return nil, err
	}
	comp.From = "templates/qt.yml"
	return []*File{comp, ci}, nil
}

// glabRepo is how glab names the project: group/project on gitlab.com,
// the project's URL elsewhere.
func glabRepo(r Repo) string {
	if r.Host == "gitlab.com" {
		return r.Path
	}
	return mustRender("gitlab-url", vals{"host": r.Host, "path": r.Path})
}

func (gitlab) variable(r Repo) []string {
	return []string{
		mustRender("glab-variable", vals{"audience": r.Audience, "repo": glabRepo(r)}),
		mustRender("gitlab-variable-ui", vals{"audience": r.Audience}),
	}
}

var (
	// alreadyIncluded: a line that, before any comment, names the
	// vendored copy, this repo's own template, or a qt component.
	alreadyIncluded = regexp.MustCompile(`(?m)^[^#\n]*(\.gitlab/ci/qt\.yml|templates/qt\.yml|/qt@\S)`)
	// includeKey is a top-level include: on its own line (a block value).
	includeKey = regexp.MustCompile(`(?m)^include:[ \t]*(#.*)?\r?$`)
	// includeInline is a top-level include: with a value on the same line.
	includeInline = regexp.MustCompile(`(?m)^include:[ \t]*[^\s#]`)
	// listItem is a block sequence entry and its indent.
	listItem = regexp.MustCompile(`^([ \t]*)- `)
)

// gitlabItem is the include entry for the vendored copy at indent, with
// the gitlab-stage lines when stage is set.
func gitlabItem(indent string, stage bool) string {
	var st string
	if stage {
		st = mustRender("gitlab-stage", vals{"indent": indent})
	}
	return mustRender("gitlab-item", vals{"indent": indent, "local": gitlabComponent, "stage": st})
}

// gitlabBlock is the commented include: block for the vendored copy.
func gitlabBlock(stage bool) string {
	return mustRender("gitlab-block", vals{"comment": mustRender("gitlab-comment", nil), "item": gitlabItem("  ", stage)})
}

// gitlabInclude plans .gitlab-ci.yml: create a minimal one, leave one that
// already includes qt, or add the include without touching the rest:
// under an existing block-list include:, else appended at the end.
// usesCopy is whether the file includes, or will include, the vendored
// copy.
func gitlabInclude(root string) (f *File, usesCopy bool, err error) {
	f = &File{Path: gitlabCI, abs: filepath.Join(root, gitlabCI)}
	old, err := os.ReadFile(f.abs)
	if errors.Is(err, os.ErrNotExist) {
		// The file's only job: it can't stay in .post.
		f.State = Create
		f.New = []byte(mustRender("gitlab-minimal", vals{"block": gitlabBlock(true)}))
		return f, true, nil
	} else if err != nil {
		return nil, false, err
	}
	f.Old = old
	s := string(old)
	if ms := alreadyIncluded.FindAllStringSubmatch(s, -1); ms != nil {
		f.State, f.Note = Same, "already includes qt"
		for _, m := range ms {
			usesCopy = usesCopy || m[1] == gitlabComponent
		}
		return f, usesCopy, nil
	}
	refuse := func(why string) (*File, bool, error) {
		f.State = Refused
		f.Note = mustRender("gitlab-refusal", vals{"why": why, "snippet": gitlabBlock(false)})
		return f, true, nil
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
		out = mustRender("gitlab-splice", vals{"before": head, "sep": "\n", "insert": gitlabItem(indent, false), "after": rest})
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
		out = mustRender("gitlab-splice", vals{"before": s, "sep": sep, "insert": gitlabBlock(false), "after": ""})
	}
	f.State, f.New = Update, []byte(out)
	f.Diff = textdiff.Unified(gitlabCI+" (now)", gitlabCI+" (qt ci setup)", string(old), out)
	return f, true, nil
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
