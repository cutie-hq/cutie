package mcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brendanstennett/quick-ticket/internal/api"
	"github.com/brendanstennett/quick-ticket/internal/control"
	"github.com/brendanstennett/quick-ticket/internal/mcp"
	"github.com/brendanstennett/quick-ticket/internal/model"
	"github.com/brendanstennett/quick-ticket/internal/tenant"
)

type bearer struct {
	tok  string
	next http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.tok)
	return b.next.RoundTrip(r)
}

func TestMCPAgentLoop(t *testing.T) {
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
	tok, _, _ := ctl.CreateToken(w.ID, "agent-7", model.ScopeWrite)
	svc := &api.Service{Ctl: ctl, Reg: reg}
	srv := httptest.NewServer((&api.Server{Svc: svc, MCP: mcp.Handler(svc, nil)}).Handler())
	defer srv.Close()

	ctx := context.Background()
	client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
	sess, err := client.Connect(ctx, &sdk.StreamableClientTransport{
		Endpoint:   srv.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearer{tok, http.DefaultTransport}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	tools, err := sess.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 14 {
		t.Fatalf("got %d tools", len(tools.Tools))
	}

	call := func(name string, args any) (string, bool) {
		t.Helper()
		res, err := sess.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res.Content[0].(*sdk.TextContent).Text, res.IsError
	}

	out, isErr := call("batch", map[string]any{"ops": []map[string]any{
		{"op": "create", "ref": "$a", "title": "first", "body": "spec A"},
		{"op": "create", "ref": "$b", "title": "second", "depends_on": []string{"$a"}},
	}})
	if isErr || !strings.Contains(out, `"$b":"T-2"`) {
		t.Fatalf("batch: %s", out)
	}
	out, _ = call("claim_next", map[string]any{})
	if !strings.Contains(out, `"id":"T-1"`) || !strings.Contains(out, `"body":"spec A"`) || !strings.Contains(out, `"holder":"agent-7"`) {
		t.Fatalf("claim: %s", out)
	}
	out, _ = call("complete", map[string]any{"id": "T-1"})
	var res struct {
		Unblocked []string `json:"unblocked"`
	}
	_ = json.Unmarshal([]byte(out), &res)
	if len(res.Unblocked) != 1 || res.Unblocked[0] != "T-2" {
		t.Fatalf("complete: %s", out)
	}
	out, isErr = call("update_ticket", map[string]any{"id": "T-1", "add_depends_on": []string{"T-2"}})
	if !isErr || !strings.Contains(out, `"code":"cycle"`) {
		t.Fatalf("cycle via MCP: %s", out)
	}
	out, _ = call("describe_workspace", map[string]any{})
	if !strings.Contains(out, `"ready_status":"todo"`) {
		t.Fatalf("describe: %s", out)
	}

	// Vocabulary is rendered into tool descriptions for new sessions.
	call("create_ticket", map[string]any{"title": "labelled", "labels": []string{"area:auth"}})
	sess2, err := client.Connect(ctx, &sdk.StreamableClientTransport{
		Endpoint:   srv.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearer{tok, http.DefaultTransport}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess2.Close()
	tools, _ = sess2.ListTools(ctx, nil)
	for _, tl := range tools.Tools {
		if tl.Name == "create_ticket" && !strings.Contains(tl.Description, "area:auth") {
			t.Fatalf("create_ticket description lacks known labels: %s", tl.Description)
		}
	}

	// Unauthenticated MCP requests are rejected.
	r, _ := http.Post(srv.URL+"/mcp", "application/json", strings.NewReader(`{}`))
	if r.StatusCode != 401 {
		t.Fatalf("unauthenticated MCP: %d", r.StatusCode)
	}
}
