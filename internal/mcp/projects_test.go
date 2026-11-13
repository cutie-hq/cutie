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
