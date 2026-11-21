package mcp_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brendanstennett/quick-ticket/internal/api"
	"github.com/brendanstennett/quick-ticket/internal/control"
	"github.com/brendanstennett/quick-ticket/internal/engine"
	"github.com/brendanstennett/quick-ticket/internal/mcp"
	"github.com/brendanstennett/quick-ticket/internal/model"
	"github.com/brendanstennett/quick-ticket/internal/tenant"
)

// Sessions learn the workspace's projects from the instructions (only when
// there is something to say), and the tools take a project.
func TestMCPProjects(t *testing.T) {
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
	var sessions []*sdk.ClientSession
	defer func() {
		for _, s := range sessions {
			s.Close()
		}
	}()
	connect := func() *sdk.ClientSession {
		t.Helper()
		c := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
		s, err := c.Connect(ctx, &sdk.StreamableClientTransport{
			Endpoint:   srv.URL + "/mcp",
			HTTPClient: &http.Client{Transport: bearer{tok, http.DefaultTransport}},
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		sessions = append(sessions, s)
		return s
	}
	call := func(s *sdk.ClientSession, name string, args any) (string, bool) {
		t.Helper()
		res, err := s.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res.Content[0].(*sdk.TextContent).Text, res.IsError
	}

	s := connect()
	if ins := s.InitializeResult().Instructions; !strings.Contains(ins, "No projects yet") {
		t.Fatalf("no projects: instructions lack the note:\n%s", ins)
	}
	if out, isErr := call(s, "create_ticket", map[string]any{"title": "x"}); !isErr || !strings.Contains(out, "create a project first") {
		t.Fatalf("create with no projects: %s", out)
	}

	addProject(t, svc, w.ID, "T")
	s = connect()
	if ins := s.InitializeResult().Instructions; strings.Contains(ins, "rojects") {
		t.Fatalf("one project needs no mention:\n%s", ins)
	}
	if out, _ := call(s, "create_ticket", map[string]any{"title": "a"}); !strings.Contains(out, `"id":"T-1"`) {
		t.Fatalf("create on the only project: %s", out)
	}

	addProject(t, svc, w.ID, "OPS")
	s = connect()
	if ins := s.InitializeResult().Instructions; !strings.Contains(ins, "Projects (ticket id prefixes): T (T), OPS (OPS). Name one when creating a ticket.") {
		t.Fatalf("several projects: instructions:\n%s", ins)
	}
	if out, isErr := call(s, "create_ticket", map[string]any{"title": "b"}); !isErr || !strings.Contains(out, "projects: T, OPS") {
		t.Fatalf("create without project: %s", out)
	}
	if out, isErr := call(s, "batch", map[string]any{"ops": []map[string]any{
		{"op": "create", "ref": "$e", "project": "OPS", "title": "epic"},
		{"op": "create", "parent": "$e", "title": "child"},
	}}); !isErr || !strings.Contains(out, `"op_index":1`) {
		t.Fatalf("batch child without project: %s", out)
	}
	if out, _ := call(s, "create_ticket", map[string]any{"project": "ops", "title": "b", "depends_on": []string{"T-1"}}); !strings.Contains(out, `"id":"OPS-1"`) {
		t.Fatalf("create on OPS: %s", out)
	}
	if out, _ := call(s, "claim_next", map[string]any{"project": "OPS"}); !strings.Contains(out, `"ticket":null`) {
		t.Fatalf("OPS-1 is blocked by T-1: %s", out)
	}
	if out, _ := call(s, "query_tickets", map[string]any{"project": "OPS"}); !strings.Contains(out, `"id":"OPS-1"`) || !strings.Contains(out, `"total":1`) {
		t.Fatalf("query OPS: %s", out)
	}
	if out, _ := call(s, "wait_for_changes", map[string]any{"since": 0, "project": "OPS"}); !strings.Contains(out, `"id":"OPS-1"`) || strings.Contains(out, `"id":"T-1"`) {
		t.Fatalf("changes in OPS: %s", out)
	}
	// exclude_actors me drops this session's own events (agent-7's tickets)
	// and keeps everyone else's (root's projects).
	if out, _ := call(s, "wait_for_changes", map[string]any{"since": 0, "exclude_actors": []string{"me"}}); !strings.Contains(out, `"type":"project.created"`) || strings.Contains(out, `"actor":"agent-7"`) {
		t.Fatalf("changes without my own: %s", out)
	}
	if out, _ := call(s, "describe_workspace", map[string]any{}); !strings.Contains(out, `"projects":[{"id":1,"prefix":"T","name":"T"},{"id":2,"prefix":"OPS","name":"OPS"}]`) {
		t.Fatalf("describe: %s", out)
	}
	if out, isErr := call(s, "get_ticket", map[string]any{"id": "1"}); !isErr || !strings.Contains(out, "needs a project prefix") {
		t.Fatalf("bare id with two projects: %s", out)
	}
}

// headers adds fixed headers to every request.
type headers struct {
	h    map[string]string
	next http.RoundTripper
}

func (h headers) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range h.h {
		r.Header.Set(k, v)
	}
	return h.next.RoundTrip(r)
}

// X-QT-Project gives a session a default project: creates (one or in a
// batch), claim_next and query_tickets use it when project is left out, and
// "*" widens to every project. An unknown prefix leaves no default.
func TestMCPDefaultProject(t *testing.T) {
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
	addProject(t, svc, w.ID, "T")
	addProject(t, svc, w.ID, "OPS")
	srv := httptest.NewServer((&api.Server{Svc: svc, MCP: mcp.Handler(svc, nil)}).Handler())
	t.Cleanup(srv.Close) // after the sessions' cleanups: Close waits for open streams
	ctx := context.Background()
	connect := func(project string) *sdk.ClientSession {
		t.Helper()
		c := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
		s, err := c.Connect(ctx, &sdk.StreamableClientTransport{
			Endpoint:   srv.URL + "/mcp",
			HTTPClient: &http.Client{Transport: headers{map[string]string{"Authorization": "Bearer " + tok, mcp.ProjectHeader: project}, http.DefaultTransport}},
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	call := func(s *sdk.ClientSession, name string, args any) (string, bool) {
		t.Helper()
		res, err := s.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res.Content[0].(*sdk.TextContent).Text, res.IsError
	}

	s := connect("ops")
	if ins := s.InitializeResult().Instructions; !strings.Contains(ins, "Default project (set by this client): OPS.") || strings.Contains(ins, "Name one when creating") {
		t.Fatalf("instructions:\n%s", ins)
	}
	if out, _ := call(s, "create_ticket", map[string]any{"title": "a"}); !strings.Contains(out, `"id":"OPS-1"`) {
		t.Fatalf("create: %s", out)
	}
	if out, _ := call(s, "batch", map[string]any{"ops": []map[string]any{
		{"op": "create", "title": "b"}, {"op": "create", "project": "T", "title": "c"},
	}}); !strings.Contains(out, `"OPS-2"`) || !strings.Contains(out, `"T-1"`) {
		t.Fatalf("batch: %s", out)
	}
	if out, _ := call(s, "query_tickets", map[string]any{}); !strings.Contains(out, `"total":2`) || strings.Contains(out, "T-1") {
		t.Fatalf("query: %s", out)
	}
	if out, _ := call(s, "query_tickets", map[string]any{"project": "*"}); !strings.Contains(out, `"total":3`) {
		t.Fatalf("query *: %s", out)
	}
	if out, _ := call(s, "claim_next", map[string]any{"project": "T"}); !strings.Contains(out, `"id":"T-1"`) {
		t.Fatalf("claim_next T: %s", out)
	}
	if out, _ := call(s, "claim_next", map[string]any{}); !strings.Contains(out, `"id":"OPS-1"`) {
		t.Fatalf("claim_next: %s", out)
	}

	s = connect("NOPE")
	if ins := s.InitializeResult().Instructions; !strings.Contains(ins, "default project NOPE, which this workspace doesn't have") {
		t.Fatalf("unknown prefix:\n%s", ins)
	}
	if out, isErr := call(s, "create_ticket", map[string]any{"title": "d"}); !isErr || !strings.Contains(out, "projects: T, OPS") {
		t.Fatalf("create with no default: %s", out)
	}
}

// On a local daemon's socket handler an MCP session needs no token: its
// actor is X-QT-As, and the session stays bound to that name.
func TestMCPLocalSocket(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "qt.db")
	reg, err := tenant.NewRegistry(dir, tenant.Options{Path: func(id string) string {
		if id == "local" {
			return db
		}
		return ""
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	svc := &api.Service{Reg: reg}
	addProject(t, svc, "local", "T")
	srv := httptest.NewServer((&api.Server{Svc: svc, MCP: mcp.Handler(svc, nil)}).LocalHandler("local", "owner"))
	defer srv.Close()
	ctx := context.Background()
	as := map[string]string{api.AsHeader: "impl-1"}
	c := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
	s, err := c.Connect(ctx, &sdk.StreamableClientTransport{
		Endpoint: srv.URL + "/mcp", HTTPClient: &http.Client{Transport: headers{as, http.DefaultTransport}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.CallTool(ctx, &sdk.CallToolParams{Name: "create_ticket", Arguments: map[string]any{"title": "a"}}); err != nil {
		t.Fatal(err)
	}
	res, err := s.CallTool(ctx, &sdk.CallToolParams{Name: "claim_next", Arguments: map[string]any{}})
	if err != nil || !strings.Contains(res.Content[0].(*sdk.TextContent).Text, `"holder":"impl-1"`) {
		t.Fatalf("claim_next: %v %v", res, err)
	}
	// No URL can reach the socket: the attachment tools return a command,
	// for a ticket (and attachment) that exists, as the session's actor.
	if _, err := svc.Write(ctx, model.Actor{Workspace: "local", Name: "impl-1", Scope: model.ScopeWrite}, model.ScopeWrite, "", func(tx *engine.Tx) (any, error) {
		return tx.Attach(1, engine.AttachInput{Name: "a.log", ContentType: "text/plain", Size: 1, SHA256: strings.Repeat("0", 64), Object: "o"})
	}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		args map[string]any
		want string // "" = an error
	}{
		{"attach_file", map[string]any{"id": "t-1", "name": "it's.log", "content_type": "text/x-log"}, `{"command":"qt attachment add T-1 FILE --name 'it'\\''s.log' --as impl-1 --type 'text/x-log'"}`},
		{"attach_file", map[string]any{"id": "T-9", "name": "a.log"}, ""},
		{"get_attachment", map[string]any{"id": "T-1", "attachment": 1}, `{"command":"qt attachment get T-1 1 -o FILE"}`},
		{"get_attachment", map[string]any{"id": "T-1", "attachment": 2}, ""},
	} {
		res, err := s.CallTool(ctx, &sdk.CallToolParams{Name: c.name, Arguments: c.args})
		if err != nil || res.IsError != (c.want == "") || (c.want != "" && res.Content[0].(*sdk.TextContent).Text != c.want) {
			t.Fatalf("%s %v on a local board: %v %v", c.name, c.args, res.Content[0].(*sdk.TextContent).Text, err)
		}
	}
	// The same session id under another name is refused.
	req, _ := http.NewRequest("POST", srv.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":9,"method":"tools/list"}`))
	req.Header.Set("Mcp-Session-Id", s.ID())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set(api.AsHeader, "impl-2")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode < 400 {
		t.Fatalf("session reused by another name: %d", resp.StatusCode)
	}
}
