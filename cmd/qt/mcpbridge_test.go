package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/extensions/skills"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brendanstennett/quick-ticket/internal/api"
	"github.com/brendanstennett/quick-ticket/internal/control"
	"github.com/brendanstennett/quick-ticket/internal/engine"
	"github.com/brendanstennett/quick-ticket/internal/mcp"
	"github.com/brendanstennett/quick-ticket/internal/model"
	"github.com/brendanstennett/quick-ticket/internal/tenant"
)

const (
	rpcInit        = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`
	rpcInitialized = `{"jsonrpc":"2.0","method":"notifications/initialized"}`
)

// rpcCall is a tools/call request.
func rpcCall(id int, tool string, args map[string]any) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args}})
	return string(b)
}

// mcpPeer is the client end of a stdio MCP server.
type mcpPeer struct {
	t     *testing.T
	in    io.WriteCloser
	lines chan string
}

func newPeer(t *testing.T, in io.WriteCloser, out io.Reader) *mcpPeer {
	p := &mcpPeer{t: t, in: in, lines: make(chan string, 16)}
	go func() {
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 64<<10), 16<<20)
		for sc.Scan() {
			p.lines <- sc.Text()
		}
		close(p.lines)
	}()
	return p
}

func (p *mcpPeer) send(msg string) {
	p.t.Helper()
	if _, err := io.WriteString(p.in, msg+"\n"); err != nil {
		p.t.Fatal(err)
	}
}

// recv is the next message; text is a tool result's text, if any.
func (p *mcpPeer) recv() (line, text string) {
	p.t.Helper()
	select {
	case line, ok := <-p.lines:
		if !ok {
			p.t.Fatal("the bridge closed stdout")
		}
		var m struct {
			Result struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			p.t.Fatalf("not one JSON message per line: %q", line)
		}
		if len(m.Result.Content) > 0 {
			text = m.Result.Content[0].Text
		}
		return line, text
	case <-time.After(15 * time.Second):
		p.t.Fatal("no answer from the bridge")
	}
	return "", ""
}

// open runs the MCP handshake.
func (p *mcpPeer) open() string {
	p.t.Helper()
	p.send(rpcInit)
	line, _ := p.recv()
	if !strings.Contains(line, `"serverInfo":{"name":"quick-ticket"`) {
		p.t.Fatalf("initialize: %s", line)
	}
	p.send(rpcInitialized)
	return line
}

// The bridge relays a hosted server's MCP, sends the default project, and
// opens a new session when the server forgets its one.
func TestBridgeHosted(t *testing.T) {
	dir := t.TempDir()
	ctl, err := control.Open(filepath.Join(dir, "system.db"))
	if err != nil {
		t.Fatal(err)
	}
	reg, err := tenant.NewRegistry(dir, tenant.Options{})
	if err != nil {
		t.Fatal(err)
	}
	w, _ := ctl.CreateWorkspace("acme")
	tok, _, _ := ctl.CreateToken(w.ID, "agent-1", model.ScopeWrite)
	svc := &api.Service{Ctl: ctl, Reg: reg}
	root := model.Actor{Workspace: w.ID, Name: "root", Scope: model.ScopeAdmin}
	for _, p := range []string{"T", "OPS"} {
		if _, err := svc.Write(context.Background(), root, model.ScopeAdmin, "", func(tx *engine.Tx) (any, error) {
			return tx.CreateProject(&engine.ProjectInput{Prefix: p, Name: p})
		}); err != nil {
			t.Fatal(err)
		}
	}
	// A fresh handler forgets every session, as a restarted server would.
	var cur atomic.Pointer[http.Handler]
	restart := func() {
		h := (&api.Server{Svc: svc, MCP: mcp.Handler(svc, nil)}).Handler()
		cur.Store(&h)
	}
	restart()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*cur.Load()).ServeHTTP(w, r) }))
	t.Cleanup(func() { srv.Close(); reg.Close(); ctl.Close() })

	b := &bridge{endpoint: srv.URL + "/mcp", http: &http.Client{}, log: io.Discard, header: http.Header{
		"Authorization": {"Bearer " + tok}, mcp.ProjectHeader: {"OPS"}}}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- b.run(context.Background(), inR, outW); outW.Close() }()
	p := newPeer(t, inW, outR)

	if line := p.open(); !strings.Contains(line, "Default project (set by this client): OPS") {
		t.Fatalf("instructions: %s", line)
	}
	p.send(rpcCall(2, "create_ticket", map[string]any{"title": "a"}))
	if _, text := p.recv(); !strings.Contains(text, `"id":"OPS-1"`) {
		t.Fatalf("create: %s", text)
	}
	restart()
	p.send(rpcCall(3, "create_ticket", map[string]any{"title": "b"}))
	if line, text := p.recv(); !strings.Contains(text, `"id":"OPS-2"`) || !strings.Contains(line, `"id":3`) {
		t.Fatalf("after the server forgot the session: %s", line)
	}
	// A bad call is answered, not dropped.
	p.send(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"nope"}}`)
	if line, _ := p.recv(); !strings.Contains(line, `"id":4`) {
		t.Fatalf("unknown tool: %s", line)
	}
	inW.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the bridge didn't end with stdin")
	}

	// A current client opens with server/discover and speaks 2026-07-28:
	// no session, and per-request headers the bridge derives from each
	// message. The default project still applies.
	cs := sdkOverBridge(t, &bridge{endpoint: srv.URL + "/mcp", http: &http.Client{}, log: io.Discard, header: http.Header{
		"Authorization": {"Bearer " + tok}, mcp.ProjectHeader: {"OPS"}}})
	if v := cs.InitializeResult().ProtocolVersion; v != "2026-07-28" {
		t.Fatalf("negotiated %s over the bridge", v)
	}
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "create_ticket", Arguments: map[string]any{"title": "c"}})
	if err != nil || res.IsError || !strings.Contains(res.Content[0].(*sdk.TextContent).Text, `"id":"OPS-3"`) {
		t.Fatalf("create_ticket on 2026-07-28: %v %v", res, err)
	}
	// The skills come through too: list, then read a helper file.
	n := 0
	for _, err := range skills.List(context.Background(), cs, nil, nil) {
		if err != nil {
			t.Fatal(err)
		}
		n++
	}
	helper := "skill://qt-commander/backends/herdr.md"
	if r, err := cs.ReadResource(context.Background(), &sdk.ReadResourceParams{URI: helper}); n == 0 || err != nil || !strings.Contains(r.Contents[0].Text, "Herdr") {
		t.Fatalf("skills over the bridge: %d listed, read %s: %v", n, helper, err)
	}
}

// sdkOverBridge connects a go-sdk client to b over stdio pipes.
func sdkOverBridge(t *testing.T, b *bridge) *sdk.ClientSession {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan struct{})
	go func() { b.run(context.Background(), inR, outW); outW.Close(); close(done) }()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	c := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
	if err := skills.AddMethods(c); err != nil {
		t.Fatal(err)
	}
	cs, err := c.Connect(ctx, &sdk.IOTransport{Reader: outR, Writer: inW}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close(); inW.Close(); <-done })
	return cs
}

// An older server is stateful (go-sdk before 2026-07-28 support): a current
// client falls back to initialize through the bridge, and the bridge opens a
// new session when the server forgets its one.
func TestBridgeStatefulServer(t *testing.T) {
	var cur atomic.Pointer[http.Handler]
	restart := func() {
		s := sdk.NewServer(&sdk.Implementation{Name: "old", Version: "0"}, nil)
		sdk.AddTool(s, &sdk.Tool{Name: "echo"}, func(_ context.Context, _ *sdk.CallToolRequest, in struct {
			X string `json:"x"`
		}) (*sdk.CallToolResult, any, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: in.X}}}, nil, nil
		})
		var h http.Handler = sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return s }, &sdk.StreamableHTTPOptions{JSONResponse: true})
		cur.Store(&h)
	}
	restart()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*cur.Load()).ServeHTTP(w, r) }))
	t.Cleanup(srv.Close)
	b := &bridge{endpoint: srv.URL, http: &http.Client{}, log: io.Discard, header: http.Header{}}
	cs := sdkOverBridge(t, b)
	if v := cs.InitializeResult().ProtocolVersion; v >= "2026-07-28" {
		t.Fatalf("a stateful server negotiated %s", v)
	}
	echo := func(x string) {
		t.Helper()
		res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "echo", Arguments: map[string]any{"x": x}})
		if err != nil || res.IsError || res.Content[0].(*sdk.TextContent).Text != x {
			t.Fatalf("echo %s: %v %v", x, res, err)
		}
	}
	echo("a")
	restart()
	echo("b")
}

// 2026-07-28 requests carry their version, method and name as headers;
// earlier ones carry none of their own.
func TestBridgeMCPHeaders(t *testing.T) {
	meta := `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}`
	for _, c := range []struct {
		msg  string
		want http.Header
	}{
		{`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_ticket",` + meta + `}}`,
			http.Header{"Mcp-Protocol-Version": {"2026-07-28"}, "Mcp-Method": {"tools/call"}, "Mcp-Name": {"get_ticket"}}},
		{`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"skill://qt-qa/SKILL.md",` + meta + `}}`,
			http.Header{"Mcp-Protocol-Version": {"2026-07-28"}, "Mcp-Method": {"resources/read"}, "Mcp-Name": {"skill://qt-qa/SKILL.md"}}},
		{`{"jsonrpc":"2.0","id":1,"method":"prompts/get","params":{"name":" café",` + meta + `}}`,
			http.Header{"Mcp-Protocol-Version": {"2026-07-28"}, "Mcp-Method": {"prompts/get"}, "Mcp-Name": {"=?base64?IGNhZsOp?="}}},
		{`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{` + meta + `}}`,
			http.Header{"Mcp-Protocol-Version": {"2026-07-28"}, "Mcp-Method": {"server/discover"}}},
		{`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_ticket"}}`, nil},
		{`{"jsonrpc":"2.0","id":1,"result":{}}`, nil},
	} {
		if got := mcpHeaders([]byte(c.msg)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.msg, got, c.want)
		}
	}
	if got := headerValue("=?base64?eA==?="); got != "=?base64?PT9iYXNlNjQ/ZUE9PT89?=" {
		t.Errorf("a value that looks encoded: %s", got)
	}
}

// startQT runs a long-lived qt with pipes for stdin and stdout.
func startQT(t *testing.T, dir string, env []string, args ...string) (*mcpPeer, *exec.Cmd) {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "QT_TEST_MAIN=1", "GORACE=atexit_sleep_ms=0"), env...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		in.Close()
		cmd.Wait()
		if t.Failed() {
			t.Logf("qt %v stderr:\n%s", args, stderr.String())
		}
	})
	return newPeer(t, in, out), cmd
}

// Two qt mcp sessions on one local board, each with its own --as, lease
// as themselves; a session survives its daemon going away, and the bridge
// leaves a daemon of another version alone.
func TestBridgeLocal(t *testing.T) {
	repo, db := initBoard(t)
	for i := range 2 {
		qtIn(t, repo, nil, "", "new", fmt.Sprintf("t%d", i)).ok(t, "new")
	}
	a, _ := startQT(t, repo, nil, "mcp", "--as", "agent-a")
	b, _ := startQT(t, repo, nil, "mcp", "--as", "agent-b")
	a.open()
	b.open()
	holders := map[string]string{}
	for name, p := range map[string]*mcpPeer{"agent-a": a, "agent-b": b} {
		p.send(rpcCall(2, "claim_next", map[string]any{}))
		_, text := p.recv()
		var out struct {
			Ticket struct {
				ID    string `json:"id"`
				Lease struct {
					Holder string `json:"holder"`
				} `json:"lease"`
			} `json:"ticket"`
		}
		if json.Unmarshal([]byte(text), &out) != nil || out.Ticket.Lease.Holder != name {
			t.Fatalf("%s claim_next: %s", name, text)
		}
		holders[out.Ticket.ID] = name
	}
	if len(holders) != 2 {
		t.Fatalf("both claimed the same ticket: %v", holders)
	}

	// The daemon goes away and another version takes over: the session
	// carries on through it, and the bridge doesn't replace it.
	stopDaemon(db)
	qtIn(t, repo, []string{"QT_TEST_VERSION=other"}, "", "ls").ok(t, "ls as another version")
	other, err := getInfo(sockPath(db))
	if err != nil {
		t.Fatal(err)
	}
	a.send(rpcCall(3, "get_ticket", map[string]any{"id": "T-1"}))
	if line, text := a.recv(); !strings.Contains(text, `"id":"T-1"`) {
		t.Fatalf("after the daemon changed: %s", line)
	}
	if info, err := getInfo(sockPath(db)); err != nil || info.PID != other.PID {
		t.Fatalf("the bridge replaced the daemon: %+v %v", info, err)
	}
	// And with no daemon at all, the next call starts one.
	stopDaemon(db)
	b.send(rpcCall(3, "workspace_stats", map[string]any{}))
	if line, text := b.recv(); !strings.Contains(text, `"leased":2`) {
		t.Fatalf("after the daemon stopped: %s", line)
	}
}

// qt mcp never creates a board.
func TestBridgeNoBoard(t *testing.T) {
	localEnv(t)
	r := qtIn(t, t.TempDir(), nil, "", "mcp")
	if r.code == 0 || !strings.Contains(r.err, "run qt init") || !strings.Contains(r.err, "never creates one") {
		t.Fatalf("%+v", r)
	}
}

// qt mcp --as is one config line for every repo: on a server's board it is
// ignored with a note, not an error.
func TestBridgeAsOnServer(t *testing.T) {
	srvURL, tok := hostedEnv(t)
	dir := t.TempDir()
	qtIn(t, dir, nil, tok, "auth", "login", "--url", srvURL, "--token-stdin").ok(t, "login")
	r := qtIn(t, dir, nil, rpcInit+"\n", "mcp", "--as", "impl-1").ok(t, "mcp")
	if !strings.Contains(r.out, `"serverInfo":{"name":"quick-ticket"`) || !strings.Contains(r.err, "--as impl-1 ignored") {
		t.Fatalf("%+v", r)
	}
	if r := qtIn(t, dir, nil, "", "ls", "--as", "impl-1"); r.code == 0 || !strings.Contains(r.err, "--as works only on a local board") {
		t.Fatalf("CLI --as on a server: %+v", r)
	}
}
