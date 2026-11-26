package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/brendanstennett/quick-ticket/internal/client"
	"github.com/brendanstennett/quick-ticket/internal/control"
)

// CI identity (T-133): in a CI job with QT_URL set and no QT_TOKEN, qt
// exchanges the job's OIDC token for a short-lived qt token, so a pipeline
// needs no stored secret.

// ciIdentity is the CI job's OIDC token and where it came from, or "" when
// this isn't a CI job that has one: QT_ID_TOKEN (GitLab id_tokens), else
// GitHub Actions' request endpoint (permissions: id-token: write), asked
// for audience QT_AUDIENCE or the server's origin.
func ciIdentity(server string) (jwt, from string, err error) {
	if v := strings.TrimSpace(os.Getenv("QT_ID_TOKEN")); v != "" {
		return v, "QT_ID_TOKEN", nil
	}
	reqURL, reqTok := os.Getenv("ACTIONS_ID_TOKEN_REQUEST_URL"), os.Getenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN")
	if reqURL == "" || reqTok == "" {
		return "", "", nil
	}
	aud := os.Getenv("QT_AUDIENCE")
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
// (in workspace QT_WORKSPACE when set).
func exchangeCIToken(server, jwt string) (string, error) {
	in := map[string]string{"jwt": jwt}
	if ws := os.Getenv("QT_WORKSPACE"); ws != "" {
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
		Example: `  qt ci policy add --issuer https://gitlab.com --audience https://qt.example.com \
    --subject 'project_path:group/repo:ref_type:branch:ref:main' --principal gitlab-ci
  qt ci policy add --issuer https://token.actions.githubusercontent.com --audience https://qt.example.com \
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
	f.StringVar(&p.audience, "audience", "", "the aud the job's token carries: this server's URL (default: QT_URL's origin, else the login's)")
	f.StringVar(&p.subject, "subject", "", "glob over the token's sub claim (* matches anything)")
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
	return group(&cobra.Command{Use: "ci", Short: "CI without stored secrets: trust policies for CI jobs' OIDC tokens"}, policy)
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
