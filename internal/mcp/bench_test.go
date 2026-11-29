package mcp_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brendanstennett/quick-ticket/internal/api"
	"github.com/brendanstennett/quick-ticket/internal/control"
	"github.com/brendanstennett/quick-ticket/internal/engine"
	"github.com/brendanstennett/quick-ticket/internal/mcp"
	"github.com/brendanstennett/quick-ticket/internal/model"
	"github.com/brendanstennett/quick-ticket/internal/tenant"
)

// BenchmarkMCPCall is one get_ticket tools/call over /mcp, end to end on
// loopback HTTP: auth, the per-request server, the read and the response.
func BenchmarkMCPCall(b *testing.B) {
	dir := b.TempDir()
	ctl, err := control.Open(filepath.Join(dir, "system.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer ctl.Close()
	reg, err := tenant.NewRegistry(dir, tenant.Options{})
	if err != nil {
		b.Fatal(err)
	}
	defer reg.Close()
	w, _ := ctl.CreateWorkspace("acme")
	tok, _, _ := ctl.CreateToken(w.ID, "agent-7", model.ScopeWrite)
	svc := &api.Service{Ctl: ctl, Reg: reg}
	root := model.Actor{Workspace: w.ID, Name: "root", Scope: model.ScopeAdmin}
	if _, err := svc.Write(context.Background(), root, model.ScopeAdmin, "", func(tx *engine.Tx) (any, error) {
		if _, err := tx.CreateProject(&engine.ProjectInput{Prefix: "T", Name: "T"}); err != nil {
			return nil, err
		}
		return tx.Create(&engine.CreateInput{Project: "T", Title: "bench", Labels: []string{"area:api", "kind:bug"}})
	}); err != nil {
		b.Fatal(err)
	}
	srv := httptest.NewServer((&api.Server{Svc: svc, MCP: mcp.Handler(svc, nil)}).Handler())
	defer srv.Close()
	ctx := context.Background()
	sess, err := sdk.NewClient(&sdk.Implementation{Name: "bench", Version: "0"}, nil).Connect(ctx, &sdk.StreamableClientTransport{
		Endpoint:   srv.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearer{tok, http.DefaultTransport}},
	}, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer sess.Close()
	params := &sdk.CallToolParams{Name: "get_ticket", Arguments: map[string]any{"id": "T-1"}}
	b.ReportAllocs()
	for b.Loop() {
		if res, err := sess.CallTool(ctx, params); err != nil || res.IsError {
			b.Fatal(res, err)
		}
	}
}
