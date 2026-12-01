package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/cutie-hq/cutie/internal/cisetup"
	"github.com/cutie-hq/cutie/internal/client"
	"github.com/cutie-hq/cutie/internal/control"
)

// CI identity (T-133): in a CI job with CUTIE_URL set and no CUTIE_TOKEN, qt
// exchanges the job's OIDC token for a short-lived qt token, so a pipeline
// needs no stored secret.

// ciIdentity is the CI job's OIDC token and where it came from, or "" when
// this isn't a CI job that has one: CUTIE_ID_TOKEN (GitLab id_tokens), else
// GitHub Actions' request endpoint (permissions: id-token: write), asked
// for audience CUTIE_AUDIENCE or the server's origin.
func ciIdentity(server string) (jwt, from string, err error) {
	if v := strings.TrimSpace(os.Getenv("CUTIE_ID_TOKEN")); v != "" {
		return v, "CUTIE_ID_TOKEN", nil
	}
	reqURL, reqTok := os.Getenv("ACTIONS_ID_TOKEN_REQUEST_URL"), os.Getenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN")
	if reqURL == "" || reqTok == "" {
		return "", "", nil
	}
	aud := os.Getenv("CUTIE_AUDIENCE")
	if aud == "" {
		aud = serverOrigin(server)
	}
	u, err := url.Parse(reqURL)
	if err != nil {
		return "", "", fmt.Errorf("ACTIONS_ID_TOKEN_REQUEST_URL: %w", err)
	}
	q := u.Query()
	q.Set("audience", aud)
	u.RawQuery = q.Encode()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+reqTok)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("GitHub Actions ID token: %w", err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var out struct {
		Value string `json:"value"`
	}
	if res.StatusCode != 200 || json.Unmarshal(body, &out) != nil || out.Value == "" {
		return "", "", fmt.Errorf("GitHub Actions ID token: HTTP %d (does the workflow grant permissions: id-token: write?)", res.StatusCode)
	}
	return out.Value, "GitHub Actions", nil
}

// serverOrigin is scheme://host of a server URL: the audience CI tokens
// are asked for by default.
func serverOrigin(server string) string {
	u, err := url.Parse(server)
	if err != nil || u.Host == "" {
		return strings.TrimRight(server, "/")
	}
	return u.Scheme + "://" + u.Host
}

// exchangeCIToken swaps a CI job's OIDC token for a qt token on server
// (in workspace CUTIE_WORKSPACE when set).
func exchangeCIToken(server, jwt string) (string, error) {
	in := map[string]string{"jwt": jwt}
	if ws := os.Getenv("CUTIE_WORKSPACE"); ws != "" {
		in["workspace"] = ws
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := client.New(server, "").Do(ctx(), "POST", "/v1/auth/ci/token", in, &out); err != nil {
		return "", fmt.Errorf("exchanging the CI job's identity token: %w", err)
	}
	return out.Token, nil
}

func ciCmd() *cobra.Command {
	var p struct {
		issuer, audience, subject, scope, principal string
		claims                                      []string
	}
	add := &cobra.Command{Use: "add", Short: "Trust a CI provider's job tokens (admin): matching jobs act as --principal with no stored secret",
		Example: `  qt ci policy add --issuer https://gitlab.com --audience https://cutie.example.com \
    --subject 'project_path:group/repo:ref_type:branch:ref:main' --principal gitlab-ci
  qt ci policy add --issuer https://token.actions.githubusercontent.com --audience https://cutie.example.com \
    --subject 'repo:owner/repo:ref:refs/heads/main' --principal github-ci`,
		Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
			claims := map[string]string{}
			for _, c := range p.claims {
				k, v, ok := strings.Cut(c, "=")
				if !ok || k == "" {
					return fmt.Errorf("--claim %q: use name=glob", c)
				}
				claims[k] = v
			}
			body := map[string]any{"issuer": p.issuer, "audience": p.audience, "subject": p.subject, "scope": p.scope, "principal": p.principal}
			if len(claims) > 0 {
				body["claims"] = claims
			}
			return call(server(), "POST", "/v1/ci/policies", body, as(func(w io.Writer, cp *control.CIPolicy) {
				fmt.Fprintf(w, "%s: jobs from %s matching %s act as %s (%s)\n", cp.ID, cp.Issuer, cp.Subject, cp.Principal, cp.Scope)
			}))
		}}
	f := add.Flags()
	f.StringVar(&p.issuer, "issuer", "", "the CI provider's OIDC issuer, e.g. https://gitlab.com or https://token.actions.githubusercontent.com")
	f.StringVar(&p.audience, "audience", "", "the aud the job's token carries: this server's URL (default: CUTIE_URL's origin, else the login's)")
	f.StringVar(&p.subject, "subject", "", "glob over the token's sub claim (* matches anything); the namespace (group or owner) must be literal, e.g. project_path:mygroup/*:... or repo:myorg/*:...")
	f.StringArrayVar(&p.claims, "claim", nil, "another claim the token must match, name=glob (repeatable), e.g. ref_protected=true")
	f.StringVar(&p.scope, "scope", "write", "read or write")
	f.StringVar(&p.principal, "principal", "", "who the job acts as, e.g. gitlab-ci (joins as a member)")
	add.MarkFlagRequired("issuer")
	add.MarkFlagRequired("subject")
	add.MarkFlagRequired("principal")
	add.PreRunE = func(*cobra.Command, []string) error {
		if p.audience == "" && tgt != nil && !tgt.local {
			p.audience = serverOrigin(tgt.url)
		}
		return nil
	}
	policy := group(&cobra.Command{Use: "policy", Short: "List, add and remove CI trust policies (admin)"},
		add,
		simpleGet("ls", "/v1/ci/policies", "List CI trust policies (admin)", as(ciPoliciesText)),
		&cobra.Command{Use: "rm <id>", Short: "Remove a CI trust policy (admin); revokes the tokens exchanged under it",
			Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, a []string) error {
				return call(server(), "DELETE", "/v1/ci/policies/"+url.PathEscape(a[0]), nil, func(json.RawMessage) error {
					fmt.Printf("removed %s\n", a[0])
					return nil
				})
			}})
	return group(&cobra.Command{Use: "ci", Short: "CI without stored secrets: trust policies for CI jobs' OIDC tokens"}, policy, ciSetupCmd())
}

func ciSetupCmd() *cobra.Command {
	var o cisetup.Options
	var branch string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "setup " + strings.Join(cisetup.Names(), "|"),
		Short: "Wire post-merge ticket completion into this repo's CI: trust policy, CI config, and the variable to set",
		Long: `Run inside the repo. Derives everything from the repo and the board qt
resolves here:

  - the remote (origin, else the only one): host and project path;
  - the default branch, from the remote's HEAD (--branch overrides);
  - the issuer: https://gitlab.com, https://<host> for a self-hosted
    GitLab, or GitHub Actions';
  - the audience: the board's URL.

Then it:

  1. registers a trust policy for exactly the default branch (admin):
     GitLab project_path:<path>:ref_type:branch:ref:<branch> with
     ref_protected=true, GitHub repo:<owner>/<repo>:ref:refs/heads/<branch>.
     An identical policy is reused; a conflicting one is refused. Not an
     admin: it prints the qt ci policy add command for one to run.
  2. writes the CI config, naming no hostname (the URL comes from the
     CUTIE_SERVER_URL CI variable). GitLab: .gitlab/ci/qt.yml (a copy of
     qt's component) and an include in .gitlab-ci.yml, appended without
     touching the rest. GitHub: .github/actions/setup-qt (a copy of qt's
     action) and .github/workflows/qt-done.yml. A copy that exists and
     differs is refused with a diff, unless --force.
  3. prints what's left for you: the command that sets CUTIE_SERVER_URL
     (never run for you), and committing the changed files.

If the server doesn't allow the issuer (a self-hosted GitLab its operator
hasn't allowed), it stops before writing any file and says what the
operator must do. --dry-run shows all of it and changes nothing.`,
		Example: `  qt ci setup gitlab
  qt ci setup github --dry-run`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, a []string) error {
			return ciSetup(cmd.OutOrStdout(), a[0], branch, o, dryRun)
		},
	}
	f := cmd.Flags()
	f.StringVar(&branch, "branch", "", "the branch whose merges complete tickets (default: the remote's default branch)")
	f.StringVar(&o.Principal, "principal", "", "who the CI job acts as (default gitlab-ci or github-ci)")
	f.StringVar(&o.Scope, "scope", "write", "the job's scope: read or write")
	f.BoolVar(&dryRun, "dry-run", false, "show the derived values, the policy and the file changes; change nothing")
	f.BoolVar(&o.Force, "force", false, "replace qt's CI files when they exist and differ")
	return cmd
}

// ciSetup is qt ci setup: plan, then the policy, then the files, then
// what's left for the user.
func ciSetup(out io.Writer, provider, branch string, o cisetup.Options, dryRun bool) error {
	if tgt.local {
		return errors.New("this repo's board is local (qt init), which CI can't reach: qt ci setup needs a hosted server (qt auth login, or CUTIE_URL and CUTIE_TOKEN; --global for your login)")
	}
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	r, ok := repoAt(wd)
	if !ok {
		return errors.New("not in a git repo: run qt ci setup inside the repo whose CI should complete tickets")
	}
	remote, rawURL := r.primaryRemote()
	if remote == "" {
		return errors.New("the repo has no origin remote (and not exactly one other): qt ci setup derives the project from it")
	}
	host, path, _ := strings.Cut(normalizeRemote(rawURL), "/")
	if host == "" || path == "" {
		return fmt.Errorf("remote %s (%s) isn't a hosted repo URL", remote, rawURL)
	}
	if branch == "" {
		if branch, err = remoteHEAD(r.top, remote); err != nil {
			return err
		}
	}
	repo := cisetup.Repo{Host: host, Path: path, Branch: branch, Audience: serverOrigin(tgt.url)}
	s, err := cisetup.Plan(provider, repo, r.top, o)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "%s project %s on %s, branch %s\nBoard %s (the policy audience and CUTIE_SERVER_URL)\n",
		s.Label(), path, host, branch, repo.Audience)
	if bad := s.Refused(); len(bad) > 0 {
		for _, f := range bad {
			fmt.Fprintf(out, "%s: refused: %s\n%s", f.Path, f.Note, f.Diff)
		}
		return errors.New("nothing changed: resolve the refused files first")
	}

	var left []string
	var list struct {
		Policies []control.CIPolicy `json:"policies"`
	}
	pol := s.Policy
	desc := fmt.Sprintf("jobs from %s matching %s%s act as %s (%s)", pol.Issuer, pol.Subject, claimsText(pol.Claims), pol.Principal, pol.Scope)
	switch err := server().Do(ctx(), "GET", "/v1/ci/policies", nil, &list); {
	case client.Code(err) == "forbidden":
		fmt.Fprintf(out, "Policy: skipped (registering one needs admin scope)\n")
		left = append(left, "an admin registers the policy:\n     "+s.PolicyCommand())
	case err != nil:
		return err
	default:
		same, conflict := s.Match(list.Policies)
		switch {
		case conflict != nil:
			return fmt.Errorf("policy %s already trusts %s for %s as %s (%s)%s: refusing to add a second one; remove it with qt ci policy rm %s and run again, or match it with --principal/--scope",
				conflict.ID, conflict.Issuer, conflict.Subject, conflict.Principal, conflict.Scope, claimsText(conflict.Claims), conflict.ID)
		case same != nil:
			fmt.Fprintf(out, "Policy: already there (%s): %s\n", same.ID, desc)
		case dryRun:
			fmt.Fprintf(out, "Policy: would register: %s\n", desc)
		default:
			body := map[string]any{"issuer": pol.Issuer, "audience": pol.Audience, "subject": pol.Subject, "scope": pol.Scope, "principal": pol.Principal}
			if len(pol.Claims) > 0 {
				body["claims"] = pol.Claims
			}
			var cp control.CIPolicy
			if err := server().Do(ctx(), "POST", "/v1/ci/policies", body, &cp); err != nil {
				if client.Code(err) == "invalid" && strings.Contains(err.Error(), "isn't allowed on this server") {
					fmt.Fprintf(out, "Policy: refused: this server doesn't allow the issuer %s\nNothing written. To continue, %s, then run qt ci setup %s again.\n", pol.Issuer, s.OperatorStep(), provider)
					return errors.New("issuer not allowed on this server")
				}
				return err
			}
			fmt.Fprintf(out, "Policy: registered %s: %s\n", cp.ID, desc)
		}
	}

	for _, f := range s.Files {
		switch f.State {
		case cisetup.Same:
			note := "already there"
			if f.Note != "" {
				note += " (" + f.Note + ")"
			}
			fmt.Fprintf(out, "%s: %s\n", f.Path, note)
			continue
		case cisetup.Create:
			if dryRun && f.From != "" {
				fmt.Fprintf(out, "%s: would create (qt's %s)\n", f.Path, f.From)
				continue
			} else if dryRun {
				fmt.Fprintf(out, "%s: would create:\n%s", f.Path, indentText(string(f.New)))
				continue
			}
			fmt.Fprintf(out, "%s: created\n", f.Path)
		case cisetup.Update:
			if dryRun {
				fmt.Fprintf(out, "%s: would change:\n%s", f.Path, f.Diff)
				continue
			}
			verb := "updated"
			if f.From != "" {
				verb = "replaced with qt's " + f.From
			}
			fmt.Fprintf(out, "%s: %s\n", f.Path, verb)
		}
		if err := f.Write(); err != nil {
			return err
		}
	}
	if dryRun {
		fmt.Fprintln(out, "(dry run: nothing changed)")
	}

	left = append(left, "set the CI variable CUTIE_SERVER_URL (not a secret):\n     "+strings.Join(s.VariableLines(), "\n     "))
	if c := s.CommitCommand(); c != "" {
		left = append(left, "commit the CI files:\n     "+c)
	}
	fmt.Fprintln(out, "Left for you:")
	for i, l := range left {
		fmt.Fprintf(out, "  %d. %s\n", i+1, l)
	}
	return nil
}

// claimsText is " (k=v, ...)" for a policy's claims, or "".
func claimsText(c map[string]string) string {
	if len(c) == 0 {
		return ""
	}
	var kv []string
	for _, k := range slices.Sorted(maps.Keys(c)) {
		kv = append(kv, k+"="+c[k])
	}
	return " (" + strings.Join(kv, ", ") + ")"
}

// indentText indents every line of s by four spaces.
func indentText(s string) string {
	var b strings.Builder
	for line := range strings.Lines(s) {
		b.WriteString("    " + line)
	}
	return b.String()
}

// remoteHEAD is remote's default branch: its HEAD as last fetched, else as
// the remote reports it now (never prompting for credentials).
func remoteHEAD(top, remote string) (string, error) {
	if out, err := exec.Command("git", "-C", top, "symbolic-ref", "--short", "refs/remotes/"+remote+"/HEAD").Output(); err == nil {
		if b := strings.TrimPrefix(strings.TrimSpace(string(out)), remote+"/"); b != "" {
			return b, nil
		}
	}
	c, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(c, "git", "-C", top, "ls-remote", "--symref", remote, "HEAD")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if os.Getenv("GIT_SSH_COMMAND") == "" {
		cmd.Env = append(cmd.Env, "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	}
	if out, err := cmd.Output(); err == nil {
		for line := range strings.Lines(string(out)) {
			if ref, ok := strings.CutPrefix(line, "ref: refs/heads/"); ok {
				if b, _, ok := strings.Cut(ref, "\t"); ok && b != "" {
					return b, nil
				}
			}
		}
	}
	return "", fmt.Errorf("can't tell %s's default branch (no refs/remotes/%s/HEAD, and asking the remote failed): pass --branch", remote, remote)
}

func ciPoliciesText(w io.Writer, r *struct {
	Policies []control.CIPolicy `json:"policies"`
}) {
	if len(r.Policies) == 0 {
		fmt.Fprintln(w, "no CI policies")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	for _, p := range r.Policies {
		var claims []string
		for _, k := range slices.Sorted(maps.Keys(p.Claims)) {
			claims = append(claims, k+"="+p.Claims[k])
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\taud %s\t%s\t%s\n", p.ID, p.Principal, p.Scope, p.Issuer, p.Audience, p.Subject, strings.Join(claims, " "))
	}
	tw.Flush()
}
