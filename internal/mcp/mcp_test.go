package mcp_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/extensions/skills"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/blob"
	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/mcp"
	"github.com/cutie-hq/cutie/internal/model"
	"github.com/cutie-hq/cutie/internal/store"
	"github.com/cutie-hq/cutie/internal/tenant"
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
	addProject(t, svc, w.ID, "T")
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
	if len(tools.Tools) != 22 { // incl. delete_comment; delete_ticket is admin-only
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
	out, _ = call("claim_next", map[string]any{"assignee": "me,-"}) // T-163: mine or unassigned
	if !strings.Contains(out, `"id":"T-1"`) || !strings.Contains(out, `"body":"spec A"`) || !strings.Contains(out, `"holder":"agent-7"`) {
		t.Fatalf("claim: %s", out)
	}
	if out, isErr = call("heartbeat", map[string]any{"id": "T-1"}); isErr || !strings.Contains(out, `"expires_at"`) {
		t.Fatalf("heartbeat: %s", out)
	}
	// A heartbeat takes no length: ttl_seconds is rejected, not ignored.
	if r, err := sess.CallTool(ctx, &sdk.CallToolParams{Name: "heartbeat",
		Arguments: map[string]any{"id": "T-1", "ttl_seconds": 600}}); err == nil && !r.IsError {
		t.Fatalf("heartbeat accepted ttl_seconds: %v", r.Content[0].(*sdk.TextContent).Text)
	}
	out, _ = call("complete", map[string]any{"id": "T-1"})
	var res struct {
		Unblocked []string `json:"unblocked"`
	}
	_ = json.Unmarshal([]byte(out), &res)
	if len(res.Unblocked) != 1 || res.Unblocked[0] != "T-2" {
		t.Fatalf("complete: %s", out)
	}
	out, _ = call("claim", map[string]any{"ids": []string{"T-1"}})
	if !strings.Contains(out, `"why":{"T-1":"status done (finished)"}`) {
		t.Fatalf("hand-picked claim of a done ticket: %s", out)
	}
	out, _ = call("update_ticket", map[string]any{"id": "T-1", "body": strings.Repeat("spec ", 400)})
	if len(out) > 64 || !strings.Contains(out, `"changed":{"body":true}`) {
		t.Fatalf("update_ticket echoed the body (%d bytes): %s", len(out), out)
	}
	mr := map[string]any{"type": "mr", "url": "https://git.example.com/r/-/merge_requests/7"}
	if out, isErr = call("update_ticket", map[string]any{"id": "T-1", "add_links": []any{mr}}); isErr {
		t.Fatalf("update_ticket add_links: %s", out)
	}
	if out, _ = call("get_ticket", map[string]any{"id": "T-1", "fields": "links"}); !strings.Contains(out, `"links":[{"type":"mr","url":"https://git.example.com/r/-/merge_requests/7"}]`) {
		t.Fatalf("get_ticket links: %s", out)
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

	// A search over the cap is a too_broad tool error, not a partial list.
	db, err := sql.Open("sqlite3", "file:"+reg.Path(w.ID)+"?_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ins, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 1000; i <= 1000+store.SearchCap; i++ {
		if _, err := ins.Exec(`INSERT INTO tickets_fts(rowid, title, body) VALUES (?, 'zzbroad', '')`, i); err != nil {
			t.Fatal(err)
		}
	}
	if err := ins.Commit(); err != nil {
		t.Fatal(err)
	}
	if out, isErr := call("query_tickets", map[string]any{"text": "zzbroad"}); !isErr ||
		!strings.Contains(out, `"code":"too_broad"`) || !strings.Contains(out, `"hint":`) {
		t.Fatalf("broad search: %s", out)
	}

	// Unauthenticated MCP requests are rejected.
	r, _ := http.Post(srv.URL+"/mcp", "application/json", strings.NewReader(`{}`))
	if r.StatusCode != 401 {
		t.Fatalf("unauthenticated MCP: %d", r.StatusCode)
	}
}

type swapBearer struct{ tok *atomic.Value }

func (b swapBearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.tok.Load().(string))
	return http.DefaultTransport.RoundTrip(r)
}

// /mcp is stateless: every request acts as its own token, so a client that
// switches tokens mid-connection (here to a read-only one from another
// workspace) can do only what the new token may, there.
func TestMCPRequestActsAsItsToken(t *testing.T) {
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
	victim, _ := ctl.CreateWorkspace("victim")
	other, _ := ctl.CreateWorkspace("other")
	vt, _, _ := ctl.CreateToken(victim.ID, "root", model.ScopeAdmin)
	ot, _, _ := ctl.CreateToken(other.ID, "mallory", model.ScopeRead)
	svc := &api.Service{Ctl: ctl, Reg: reg}
	addProject(t, svc, victim.ID, "T")
	addProject(t, svc, other.ID, "T")
	srv := httptest.NewServer((&api.Server{Svc: svc, MCP: mcp.Handler(svc, nil)}).Handler())
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var tok atomic.Value
	tok.Store(vt)
	client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
	sess, err := client.Connect(ctx, &sdk.StreamableClientTransport{
		Endpoint:   srv.URL + "/mcp",
		HTTPClient: &http.Client{Transport: swapBearer{&tok}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	// Out-of-range priority cursor: a tool error, not a process crash.
	res, err := sess.CallTool(ctx, &sdk.CallToolParams{Name: "query_tickets",
		Arguments: map[string]any{"order": "priority", "cursor": "-1.0"}})
	if err != nil || !res.IsError || !strings.Contains(res.Content[0].(*sdk.TextContent).Text, `"code":"invalid"`) {
		t.Fatalf("bad cursor: res=%v err=%v", res, err)
	}

	tok.Store(ot)
	res, err = sess.CallTool(ctx, &sdk.CallToolParams{Name: "create_ticket", Arguments: map[string]any{"title": "pwned"}})
	if err != nil || !res.IsError || !strings.Contains(res.Content[0].(*sdk.TextContent).Text, `"code":"forbidden"`) {
		t.Fatalf("create_ticket as the read token: res=%v err=%v", res, err)
	}
	var count uint64
	h, _ := reg.Get(ctx, victim.ID)
	_ = h.Tenant.Read(func(st *engine.State) error { count = st.Count(); return nil })
	if count != 0 {
		t.Fatalf("victim workspace has %d tickets", count)
	}
}

// countingBody counts the bytes the server pulls from a request body.
type countingBody struct {
	r io.Reader
	n int64
}

func (c *countingBody) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func (c *countingBody) Close() error { return nil }

// /mcp bodies are capped at 4 MiB like /v1: an oversized request is refused
// without the server buffering it, and a normal request still works.
func TestMCPBodyCap(t *testing.T) {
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
	h := (&api.Server{Svc: svc, MCP: mcp.Handler(svc, nil)}).Handler()

	const maxBody = 4 << 20
	initialize := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`
	// Trailing JSON whitespace: still a valid initialize, just too big.
	big := initialize + strings.Repeat(" ", maxBody)

	post := func(body string, declared bool) (*httptest.ResponseRecorder, *countingBody) {
		t.Helper()
		cb := &countingBody{r: strings.NewReader(body)}
		req := httptest.NewRequest("POST", "/mcp", nil)
		req.Body = cb
		req.ContentLength = -1
		if declared {
			req.ContentLength = int64(len(body))
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec, cb
	}

	rec, cb := post(initialize, true)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"serverInfo"`) {
		t.Fatalf("normal initialize: %d %s", rec.Code, rec.Body.String())
	}

	// Declared oversize: refused unread, with the /v1 error.
	rec, cb = post(big, true)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), `"code":"invalid"`) || rec.Body.Len() > 200 {
		t.Fatalf("declared oversize: %d %s", rec.Code, rec.Body.String())
	}
	if cb.n != 0 {
		t.Fatalf("declared oversize: server read %d bytes", cb.n)
	}

	// Unknown length (chunked): reading stops at the cap.
	rec, cb = post(big, false)
	if rec.Code < 400 || rec.Code >= 500 || rec.Body.Len() > 200 {
		t.Fatalf("chunked oversize: %d %s", rec.Code, rec.Body.String())
	}
	if cb.n > maxBody+1 {
		t.Fatalf("chunked oversize: server read %d bytes, cap %d", cb.n, maxBody)
	}
}

// The destructive tools are listed only to admin sessions; a write-scope
// agent never sees them.
func TestMCPDeleteToolsAdminOnly(t *testing.T) {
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
	adminTok, _, _ := ctl.CreateToken(w.ID, "root", model.ScopeAdmin)
	writeTok, _, _ := ctl.CreateToken(w.ID, "agent-7", model.ScopeWrite)
	svc := &api.Service{Ctl: ctl, Reg: reg}
	addProject(t, svc, w.ID, "T")
	srv := httptest.NewServer((&api.Server{Svc: svc, MCP: mcp.Handler(svc, nil)}).Handler())
	defer srv.Close() // runs after the sessions close: Close waits for open streams
	var sessions []*sdk.ClientSession
	defer func() {
		for _, s := range sessions {
			s.Close()
		}
	}()
	ctx := context.Background()
	connect := func(tok string) *sdk.ClientSession {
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
	names := func(s *sdk.ClientSession) map[string]*sdk.Tool {
		tools, err := s.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]*sdk.Tool{}
		for _, tl := range tools.Tools {
			m[tl.Name] = tl
		}
		return m
	}
	writer := connect(writeTok)
	if m := names(writer); m["delete_ticket"] != nil || m["delete_comment"] == nil {
		t.Fatal("write session: want delete_comment and no delete_ticket")
	}
	admin := connect(adminTok)
	m := names(admin)
	if m["delete_ticket"] == nil || m["delete_comment"] == nil {
		t.Fatal("admin session is missing delete tools")
	}
	if d := m["delete_ticket"].Description; !strings.HasPrefix(d, "Permanently deletes the ticket and cannot be undone. Prefer update_ticket(status=cancelled) unless the ticket was created by mistake.") {
		t.Fatalf("delete_ticket description: %s", d)
	}
	call := func(name string, args any) (string, bool) {
		t.Helper()
		res, err := admin.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res.Content[0].(*sdk.TextContent).Text, res.IsError
	}
	call("create_ticket", map[string]any{"title": "oops"})
	call("add_comment", map[string]any{"id": "T-1", "body": "c"})
	if out, isErr := call("delete_comment", map[string]any{"id": "T-1", "comment": 1}); isErr || out != `{"id":"T-1","comment":1,"deleted":true}` {
		t.Fatalf("delete_comment: %s", out)
	}
	// A write session deletes its own comment but not the admin's.
	callAs := func(cs *sdk.ClientSession, name string, args any) (string, bool) {
		t.Helper()
		res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res.Content[0].(*sdk.TextContent).Text, res.IsError
	}
	call("add_comment", map[string]any{"id": "T-1", "body": "admin's"})        // comment 2
	callAs(writer, "add_comment", map[string]any{"id": "T-1", "body": "mine"}) // comment 3
	if out, isErr := callAs(writer, "delete_comment", map[string]any{"id": "T-1", "comment": 2}); !isErr || !strings.Contains(out, "forbidden") {
		t.Fatalf("write session on admin's comment: %s", out)
	}
	if out, isErr := callAs(writer, "delete_comment", map[string]any{"id": "T-1", "comment": 3}); isErr || out != `{"id":"T-1","comment":3,"deleted":true}` {
		t.Fatalf("write session on its own comment: %s", out)
	}
	if out, isErr := call("delete_ticket", map[string]any{"id": "T-1", "if_version": 2}); !isErr || !strings.Contains(out, "version_conflict") {
		t.Fatalf("stale delete_ticket: %s", out)
	}
	if out, isErr := call("delete_ticket", map[string]any{"id": "T-1", "if_version": 1}); isErr || out != `{"id":"T-1","deleted":true}` {
		t.Fatalf("delete_ticket: %s", out)
	}
}

func TestMCPListLabels(t *testing.T) {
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
	writeTok, _, _ := ctl.CreateToken(w.ID, "agent-7", model.ScopeWrite)
	readTok, _, _ := ctl.CreateToken(w.ID, "viewer", model.ScopeRead)
	svc := &api.Service{Ctl: ctl, Reg: reg}
	addProject(t, svc, w.ID, "T")
	srv := httptest.NewServer((&api.Server{Svc: svc, MCP: mcp.Handler(svc, nil)}).Handler())
	defer srv.Close() // runs after the sessions close: Close waits for open streams
	var sessions []*sdk.ClientSession
	defer func() {
		for _, s := range sessions {
			s.Close()
		}
	}()
	ctx := context.Background()
	connect := func(tok string) *sdk.ClientSession {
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
	callAs := func(cs *sdk.ClientSession, name string, args any) (string, bool) {
		t.Helper()
		res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res.Content[0].(*sdk.TextContent).Text, res.IsError
	}
	writer := connect(writeTok)
	for _, ls := range [][]string{{"kind:bug", "sprint:1"}, {"kind:bug", "sprint:2"}, {"spring"}, {"found-in:qa"}} {
		if out, isErr := callAs(writer, "create_ticket", map[string]any{"title": "t", "labels": ls}); isErr {
			t.Fatalf("create: %s", out)
		}
	}

	// A read-only session sees the tool, marked read-only.
	reader := connect(readTok)
	tools, err := reader.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var tool *sdk.Tool
	for _, tl := range tools.Tools {
		if tl.Name == "list_labels" {
			tool = tl
		}
	}
	if tool == nil || tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
		t.Fatalf("list_labels missing or not read-only: %+v", tool)
	}

	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{}, `{"labels":[{"name":"kind:bug","count":2},{"name":"sprint:1","count":1},{"name":"sprint:2","count":1},{"name":"spring","count":1},{"name":"found-in:qa","count":1}]}`},
		{map[string]any{"in": []string{"sprint:*"}}, `{"labels":[{"name":"sprint:1","count":1},{"name":"sprint:2","count":1}]}`},
		{map[string]any{"in": []string{"spr*"}}, `{"labels":[{"name":"sprint:1","count":1},{"name":"sprint:2","count":1},{"name":"spring","count":1}]}`},
		{map[string]any{"in": []string{"sprint:*", "kind:bug"}, "not_in": []string{"sprint:2"}}, `{"labels":[{"name":"kind:bug","count":2},{"name":"sprint:1","count":1}]}`},
		{map[string]any{"not_in": []string{"kind:*", "sprint:*"}}, `{"labels":[{"name":"spring","count":1},{"name":"found-in:qa","count":1}]}`},
		{map[string]any{"in": []string{"area:*"}}, `{"labels":[]}`},
	} {
		if out, isErr := callAs(reader, "list_labels", c.args); isErr || out != c.want {
			t.Errorf("list_labels(%v) = %s, want %s", c.args, out, c.want)
		}
	}
	for _, args := range []map[string]any{
		{"in": []string{""}},
		{"in": []string{"a*b"}},
		{"not_in": []string{"a,,b"}},
	} {
		if out, isErr := callAs(reader, "list_labels", args); !isErr || !strings.Contains(out, `"code":"invalid"`) {
			t.Errorf("list_labels(%v) = %s, want invalid", args, out)
		}
	}
}

// addProject creates a project in workspace ws: there is no default, so a
// test names its own.
func addProject(t *testing.T, svc *api.Service, ws, prefix string) {
	t.Helper()
	a := model.Actor{Workspace: ws, Name: "root", Scope: model.ScopeAdmin}
	if _, err := svc.Write(context.Background(), a, model.ScopeAdmin, "", func(tx *engine.Tx) (any, error) {
		return tx.CreateProject(&engine.ProjectInput{Prefix: prefix, Name: prefix})
	}); err != nil {
		t.Fatal(err)
	}
}

// TestMCPSmoke calls every registered tool once on its happy path, plus the
// few failures whose response shape agents rely on. Its guard lists the
// tools the server registers and fails on any this test never called with
// success, so a new tool needs one smoke call here and nothing more. Edge
// cases belong in internal/engine tests.
func TestMCPSmoke(t *testing.T) {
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
	writeTok, _, _ := ctl.CreateToken(w.ID, "agent-7", model.ScopeWrite)
	adminTok, _, _ := ctl.CreateToken(w.ID, "root", model.ScopeAdmin)
	readTok, _, _ := ctl.CreateToken(w.ID, "viewer", model.ScopeRead)
	blobs, err := blob.NewFS(filepath.Join(dir, "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	svc := &api.Service{Ctl: ctl, Reg: reg, Blobs: blobs}
	addProject(t, svc, w.ID, "T")
	srv := httptest.NewServer((&api.Server{Svc: svc, MCP: mcp.Handler(svc, nil)}).Handler())
	defer srv.Close() // runs after the sessions close: Close waits for open streams
	var sessions []*sdk.ClientSession
	defer func() {
		for _, s := range sessions {
			s.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	connect := func(tok string) *sdk.ClientSession {
		t.Helper()
		c := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
		if err := skills.AddMethods(c); err != nil {
			t.Fatal(err)
		}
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
	agent, admin, reader := connect(writeTok), connect(adminTok), connect(readTok)

	called := map[string]bool{} // tools that returned a non-error result
	callAs := func(cs *sdk.ClientSession, name string, args any) (string, bool) {
		t.Helper()
		res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !res.IsError {
			called[name] = true
		}
		return res.Content[0].(*sdk.TextContent).Text, res.IsError
	}
	call := func(name string, args any) string {
		t.Helper()
		out, isErr := callAs(agent, name, args)
		if isErr {
			t.Fatalf("%s: %s", name, out)
		}
		return out
	}
	want := func(name, out string, subs ...string) {
		t.Helper()
		for _, s := range subs {
			if !strings.Contains(out, s) {
				t.Fatalf("%s: want %s in %s", name, s, out)
			}
		}
	}

	var start struct {
		Cursor uint64 `json:"cursor"`
	}
	if err := json.Unmarshal([]byte(call("wait_for_changes", map[string]any{})), &start); err != nil {
		t.Fatal(err)
	}

	// Create, read, find.
	want("create_ticket", call("create_ticket", map[string]any{"title": "smoke", "body": "spec", "labels": []string{"area:smoke"}}), `"id":"T-1"`)
	want("batch", call("batch", map[string]any{"ops": []map[string]any{
		{"op": "create", "ref": "$a", "title": "a"},
		{"op": "create", "ref": "$b", "title": "b", "depends_on": []string{"$a"}},
	}}), `"$a":"T-2"`, `"$b":"T-3"`)
	want("get_ticket", call("get_ticket", map[string]any{"id": "T-1", "fields": "+body"}), `"body":"spec"`)
	want("query_tickets", call("query_tickets", map[string]any{"labels": []string{"area:smoke"}}), `"id":"T-1"`)
	want("query_tickets reporter=me", call("query_tickets", map[string]any{"reporter": "me", "labels": []string{"area:smoke"}, "fields": "+reporter"}), `"reporter":"`)

	// Work it through two stages.
	want("claim_next", call("claim_next", map[string]any{}), `"id":"T-1"`, `"holder":"agent-7"`)
	want("heartbeat", call("heartbeat", map[string]any{"id": "T-1"}), `"expires_at"`)
	want("add_comment", call("add_comment", map[string]any{"id": "T-1", "body": "note"}), `"comment":1`)
	want("delete_comment", call("delete_comment", map[string]any{"id": "T-1", "comment": 1}), `"deleted":true`)
	want("add_comment outcome", call("add_comment", map[string]any{"id": "T-1", "body": "stage done", "outcome": "passed"}), `"comment":2`)
	want("get_ticket outcome", call("get_ticket", map[string]any{"id": "T-1", "fields": "+comments"}), `"outcome":"passed"`)
	want("get_ticket all", call("get_ticket", map[string]any{"id": "T-1", "fields": "all"}), `"body":"spec"`, `"outcome":"passed"`)
	// A stage's outcome rides in a batch with its hand-off (T-228).
	want("batch outcome", call("batch", map[string]any{"ops": []map[string]any{
		{"op": "comment", "id": "T-2", "body": "stage failed", "outcome": "failed"},
	}}), `"comment":3`)
	want("get_ticket batch outcome", call("get_ticket", map[string]any{"id": "T-2", "fields": "+comments"}), `"outcome":"failed"`)
	// Attachments: the tools hand out URLs; the bytes go over plain HTTP.
	var link api.SignedURL
	_ = json.Unmarshal([]byte(call("attach_file", map[string]any{"id": "T-1", "name": "log.txt"})), &link)
	if !strings.HasPrefix(link.URL, srv.URL+"/v1/signed/") {
		t.Fatalf("attach_file: %+v", link)
	}
	put, _ := http.NewRequest("PUT", link.URL, strings.NewReader("all good"))
	if res, err := http.DefaultClient.Do(put); err != nil || res.StatusCode != 201 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("PUT to attach_file's url: %v %s %v", res.StatusCode, b, err)
	}
	want("get_ticket", call("get_ticket", map[string]any{"id": "T-1", "fields": "attachments"}), `"name":"log.txt"`, `"author":"agent-7"`)
	_ = json.Unmarshal([]byte(must(callAs(reader, "get_attachment", map[string]any{"id": "T-1", "attachment": 1}))), &link)
	if res, err := http.Get(link.URL); err != nil || res.StatusCode != 200 {
		t.Fatalf("GET get_attachment's url: %v %v", res, err)
	} else if b, _ := io.ReadAll(res.Body); string(b) != "all good" {
		t.Fatalf("downloaded %q", b)
	}
	want("remove_attachment", call("remove_attachment", map[string]any{"id": "T-1", "attachment": 1}), `"attachment":1`, `"deleted":true`)
	want("advance", call("advance", map[string]any{"id": "T-1", "to": "in_review", "hold": true}), `"status":"in_review"`, `"lease":{"holder":"agent-7"`)
	want("release", call("release", map[string]any{"id": "T-1"}), `"id":"T-1"`)
	want("claim", call("claim", map[string]any{"ids": []string{"T-1"}}), `"holder":"agent-7"`)
	want("complete", call("complete", map[string]any{"id": "T-1"}), `"status":"done"`)

	// Reads over the workspace.
	want("get_plan", call("get_plan", map[string]any{"id": "T-3"}), `"T-2"`)
	want("ticket_history", call("ticket_history", map[string]any{"id": "T-1"}), `lease`)
	want("workspace_stats", call("workspace_stats", map[string]any{}), `"ready"`)
	want("describe_workspace", call("describe_workspace", map[string]any{}), `"ready_status":"todo"`)
	want("describe_workspace members", call("describe_workspace", map[string]any{}), `"members":["agent-7"`)
	want("list_labels", call("list_labels", map[string]any{}), `"area:smoke"`)
	want("wait_for_changes", call("wait_for_changes", map[string]any{"since": start.Cursor, "wait_seconds": 1}), `"ticket.created"`)

	// A stale if_version carries the current state: no re-read needed.
	out, isErr := callAs(agent, "update_ticket", map[string]any{"id": "T-1", "if_version": 1, "title": "x"})
	if !isErr {
		t.Fatalf("stale update_ticket: %s", out)
	}
	want("stale update_ticket", out, `"code":"version_conflict"`, `"current":{"id":"T-1"`, `"status":"done"`)
	var conflict struct {
		Error struct {
			Extra struct {
				CurrentVersion uint64 `json:"current_version"`
			} `json:"extra"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &conflict); err != nil || conflict.Error.Extra.CurrentVersion < 2 {
		t.Fatalf("stale update_ticket: %s", out)
	}
	want("update_ticket", call("update_ticket", map[string]any{"id": "T-1", "if_version": conflict.Error.Extra.CurrentVersion, "title": "smoked"}), `"changed":{"title":true}`)

	// A read token can't write; a cursor ahead of the log is a reset.
	if out, isErr := callAs(reader, "create_ticket", map[string]any{"title": "nope"}); !isErr {
		t.Fatalf("read-scope create_ticket: %s", out)
	} else {
		want("read-scope create_ticket", out, `"code":"forbidden"`)
	}
	if out, isErr := callAs(agent, "wait_for_changes", map[string]any{"since": 1 << 40}); !isErr {
		t.Fatalf("bogus cursor: %s", out)
	} else {
		want("bogus cursor", out, `"code":"cursor_reset"`)
	}

	if out, isErr := callAs(admin, "delete_ticket", map[string]any{"id": "T-1", "if_version": conflict.Error.Extra.CurrentVersion + 1}); isErr || out != `{"id":"T-1","deleted":true}` {
		t.Fatalf("delete_ticket: %s", out)
	}

	// Skills (SEP-2640) on protocol 2026-07-28: every skill listed is
	// fetched, and every file in its manifest is read and matches its
	// digest and size (and SKILL.md its frontmatter).
	if v := agent.InitializeResult().ProtocolVersion; v != "2026-07-28" {
		t.Fatalf("negotiated %s", v)
	}
	// Hosts name the skills <server>:<skill>, so the server is cutie.
	if n := agent.InitializeResult().ServerInfo.Name; n != "cutie" {
		t.Fatalf("server name %q", n)
	}
	var names []string
	for sk, err := range skills.List(ctx, agent, nil, nil) {
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, sk.Frontmatter.Name())
		got, err := skills.Get(ctx, agent, &skills.GetSkillParams{URI: sk.URI})
		if err != nil || !reflect.DeepEqual(got.Skill, sk) {
			t.Fatalf("skills/get %s: %v %+v", sk.URI, err, got)
		}
		files, _ := sk.Resources.List()
		for _, f := range files {
			res, err := agent.ReadResource(ctx, &sdk.ReadResourceParams{URI: f.URI})
			if err != nil || len(res.Contents) != 1 {
				t.Fatalf("resources/read %s: %v", f.URI, err)
			}
			verify := skills.VerifyResource(sk, f.URI, []byte(res.Contents[0].Text))
			if f.URI == sk.URI {
				verify = skills.VerifySkillMD(sk, []byte(res.Contents[0].Text))
			}
			if verify != nil {
				t.Errorf("%s: %v", f.URI, verify)
			}
		}
	}
	if want := []string{"commander", "mr-review", "pair", "qa", "review-loop", "review", "setup", "skill"}; !slices.Equal(names, want) {
		t.Errorf("skills %v, want %v", names, want)
	}
	if caps := agent.InitializeResult().Capabilities; caps.Prompts != nil || caps.Tools.ListChanged {
		t.Errorf("capabilities %+v: no prompts, no listChanged", caps)
	}

	// Guard: every tool any session can see was called with success.
	for _, cs := range []*sdk.ClientSession{reader, agent, admin} {
		tools, err := cs.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tl := range tools.Tools {
			if !called[tl.Name] {
				t.Errorf("tool %s has no smoke call: add one happy-path call to TestMCPSmoke", tl.Name)
				called[tl.Name] = true // report once
			}
		}
	}
}

// must returns a tool's output, failing on an error result.
func must(out string, isErr bool) string {
	if isErr {
		panic(out)
	}
	return out
}
