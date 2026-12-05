package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/auth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/mcp"
	"github.com/cutie-hq/cutie/internal/model"
	"github.com/cutie-hq/cutie/internal/tenant"
)

// TestMCPOAuthConnect connects the go-sdk's own MCP OAuth client (protected
// resource and server metadata discovery, dynamic registration, PKCE,
// resource indicator) to qt with no token configured. Its browser step is
// played through the approve page's API, signed in with a token: a server
// without OIDC, so it offers MCP OAuth only with insecure token minting
// (T-169). Revoking the token disconnects it.
func TestMCPOAuthConnect(t *testing.T) {
	dir := t.TempDir()
	ctl, err := control.Open(filepath.Join(dir, "system.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ctl.Close()
	reg, err := tenant.NewRegistry(dir, tenant.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	w, _ := ctl.CreateWorkspace("acme")
	ann, _, _ := ctl.CreateToken(w.ID, "ann", model.ScopeWrite)
	svc := &api.Service{Ctl: ctl, Reg: reg}
	addProject(t, svc, w.ID, "T")
	srv := httptest.NewServer((&api.Server{Svc: svc, MCP: mcp.Handler(svc, nil), InsecureTokenMinting: true}).Handler())
	defer srv.Close()

	// Ann signs the browser in with her token (a same-origin request).
	req, _ := http.NewRequest("POST", srv.URL+"/v1/session", strings.NewReader(`{"token":"`+ann+`"}`))
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	var cookie *http.Cookie
	for _, c := range res.Cookies() {
		if c.Name == api.SessionCookie {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatalf("no session cookie: %d", res.StatusCode)
	}

	// The browser: the authorization URL is the approve page; approving
	// sends it back to the client's redirect URI with the code.
	approvals := 0
	approve := func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
		approvals++
		if approvals > 1 {
			return nil, errors.New("not approved again")
		}
		u, err := url.Parse(args.URL)
		if err != nil || u.Path != "/oauth/authorize" {
			t.Errorf("authorization URL %q", args.URL)
		}
		if u.Query().Get("resource") != srv.URL+"/mcp" {
			t.Errorf("resource %q", u.Query().Get("resource"))
		}
		body, _ := json.Marshal(map[string]any{"request": u.RawQuery, "approve": true})
		req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/v1/oauth/authorize", strings.NewReader(string(body)))
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.AddCookie(cookie)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		var out api.OAuthRedirect
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil || res.StatusCode != 200 {
			return nil, errors.New("approve failed: " + res.Status)
		}
		back, err := url.Parse(out.Redirect)
		if err != nil {
			return nil, err
		}
		if back.Query().Get("iss") != srv.URL {
			t.Errorf("iss %q", back.Query().Get("iss"))
		}
		return &auth.AuthorizationResult{Code: back.Query().Get("code"), State: back.Query().Get("state"), Iss: back.Query().Get("iss")}, nil
	}
	h, err := auth.NewAuthorizationCodeHandler(&auth.AuthorizationCodeHandlerConfig{
		DynamicClientRegistrationConfig: &auth.DynamicClientRegistrationConfig{Metadata: &oauthex.ClientRegistrationMetadata{
			ClientName: "Test client", RedirectURIs: []string{"http://localhost:43210/callback"},
		}},
		AuthorizationCodeFetcher: approve,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
	sess, err := client.Connect(ctx, &sdk.StreamableClientTransport{Endpoint: srv.URL + "/mcp", OAuthHandler: h}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	out, err := sess.CallTool(ctx, &sdk.CallToolParams{Name: "create_ticket", Arguments: map[string]any{"title": "via OAuth"}})
	if err != nil || out.IsError || !strings.Contains(out.Content[0].(*sdk.TextContent).Text, `"id":"T-1"`) {
		t.Fatalf("create_ticket: %v %+v", err, out)
	}

	// The credential is ann's, named for the client; revoking it (as the
	// web UI does) disconnects the client, which can't re-authorize here.
	ts, _ := ctl.TokensOwnedBy(w.ID, "ann")
	var id string
	for _, ti := range ts {
		if ti.Name == "Test client (localhost)" && ti.ExpiresAt != nil {
			id = ti.ID
		}
	}
	if id == "" {
		t.Fatalf("no OAuth token among %+v", ts)
	}
	req, _ = http.NewRequest("DELETE", srv.URL+"/v1/tokens/"+id, nil)
	req.Header.Set("Authorization", "Bearer "+ann)
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 204 {
		t.Fatalf("revoke: %v %v", err, res)
	}
	if _, err := sess.CallTool(ctx, &sdk.CallToolParams{Name: "list_labels", Arguments: map[string]any{}}); err == nil {
		t.Fatal("a revoked OAuth token still works")
	}
	if approvals != 2 {
		t.Fatalf("the client asked for approval %d times, want 2 (once more after the 401)", approvals)
	}
}
