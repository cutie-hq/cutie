package cisetup

import (
	"errors"

	setupqt "github.com/brendanstennett/quick-ticket/actions/setup-qt"
)

// github vendors actions/setup-qt as .github/actions/setup-qt and writes a
// workflow that uses it on pushes to the default branch.
type github struct{}

const (
	githubAction   = ".github/actions/setup-qt"
	githubWorkflow = ".github/workflows/qt-done.yml"
	githubIssuer   = "https://token.actions.githubusercontent.com"
)

func (github) name() string  { return "github" }
func (github) label() string { return "GitHub Actions" }

func (github) check(r Repo) error {
	if r.Host != "github.com" {
		return errors.New("qt ci setup github needs a github.com remote (GitHub Enterprise Server's issuer differs); for GitLab use qt ci setup gitlab")
	}
	return nil
}

func (github) policy(r Repo) Policy {
	return Policy{
		Issuer:    githubIssuer,
		Audience:  r.Audience,
		Subject:   mustRender("github-subject", vals{"path": r.Path, "branch": r.Branch}),
		Principal: "github-ci",
	}
}

func (github) files(r Repo, root string, force bool) ([]*File, error) {
	action, err := vendored(root, githubAction+"/action.yml", setupqt.ActionYML, force)
	if err != nil {
		return nil, err
	}
	action.From = "actions/setup-qt/action.yml"
	wf, err := render("github-workflow", vals{"branch": r.Branch,
		"ref": mustRender("github-ref", vals{"branch": r.Branch}), "action": githubAction})
	if err != nil {
		return nil, err
	}
	workflow, err := vendored(root, githubWorkflow, []byte(wf), force)
	if err != nil {
		return nil, err
	}
	return []*File{action, workflow}, nil
}

func (github) variable(r Repo) []string {
	return []string{mustRender("gh-variable", vals{"audience": r.Audience, "repo": r.Path})}
}
