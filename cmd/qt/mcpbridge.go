package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/brendanstennett/quick-ticket/internal/api"
	"github.com/brendanstennett/quick-ticket/internal/client"
	"github.com/brendanstennett/quick-ticket/internal/mcp"
)

func mcpCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Serve MCP over stdio for the board qt resolves here (local or hosted)",
		Long: `qt mcp is an MCP server on stdin/stdout for agents (e.g. claude mcp add
quick-ticket -- qt mcp). It finds the board the way every qt command does:
a local board through its daemon (no token; --as names this session's agent),
else the global login's server with its token and the repo's project as the
session's default project. It never creates a board: run qt init first.

qt mcp setup registers it with Claude Code or OpenCode in one command.`,
		Args:              cobra.NoArgs,
		PersistentPreRunE: func(*cobra.Command, []string) error { return nil },
		RunE: func(cmd *cobra.Command, _ []string) error {
			asOnlyLocal = true
			t, err := resolveTarget()
			if errors.Is(err, errNoBoard) {
				return errors.New("no quick-ticket board here: run qt init (or qt auth login for a server); qt mcp never creates one")
			}
			if err != nil {
				return err
			}
			b := &bridge{header: http.Header{}, log: cmd.ErrOrStderr()}
			if t.local {
				// Any daemon version will do: MCP tolerates it, and replacing
				// it would fight a newer qt on the same board.
				if err := ensureDaemon(t.db, false, false); err != nil {
					return err
				}
				c := localClient(t.db, t.as)
				b.endpoint, b.http = c.BaseURL+"/mcp", c.HTTP
				b.header.Set(api.AsHeader, t.as)
			} else {
				c := client.New(t.url, t.token)
				b.endpoint, b.http = c.BaseURL+"/mcp", c.HTTP
				b.header.Set("Authorization", "Bearer "+t.token)
			}
			if t.project != "" {
				b.header.Set(mcp.ProjectHeader, t.project)
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return b.run(ctx, cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
	cmd.AddCommand(mcpSetupCmd())
	return cmd
}

// bridge relays MCP between stdio (one JSON-RPC message per line) and a
// streamable-HTTP endpoint. It keeps the client's initialize request, so
// when the server forgets the session (a local daemon that exited while
// idle or was replaced, a restarted server, the session timeout) it opens
// a new one and retries, and the agent never notices. A stateless server
// (protocol 2026-07-28, which the client opens with server/discover instead
// of initialize) has no session to forget: each request stands alone, with
// the headers mcpHeaders derives from it.
type bridge struct {
	endpoint string
	http     *http.Client
	header   http.Header
	log      io.Writer

	outMu sync.Mutex
	out   io.Writer

	mu       sync.Mutex
	session  string // Mcp-Session-Id
	protocol string // negotiated protocol version
	initReq  []byte // the client's initialize request
	gen      int    // bumped by every re-initialize

	reinitMu sync.Mutex
}

// rpcMsg is what the bridge reads of a JSON-RPC message.
type rpcMsg struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
}

// protocol20260728 is the first MCP revision without sessions: each request
// carries its version in _meta, and over HTTP the server checks the
// Mcp-Protocol-Version, Mcp-Method and Mcp-Name headers against the body.
const protocol20260728 = "2026-07-28"

// mcpHeaders are the headers a 2026-07-28 request needs over HTTP (SEP-2243),
// read from the message itself; nil for an earlier-protocol message, which
// rides the session's negotiated version.
func mcpHeaders(msg []byte) http.Header {
	var m struct {
		Method string `json:"method"`
		Params struct {
			Meta map[string]any `json:"_meta"`
			Name *string        `json:"name"`
			URI  *string        `json:"uri"`
		} `json:"params"`
	}
	if json.Unmarshal(msg, &m) != nil || m.Method == "" {
		return nil
	}
	v, _ := m.Params.Meta["io.modelcontextprotocol/protocolVersion"].(string)
	if v < protocol20260728 {
		return nil
	}
	h := http.Header{"Mcp-Protocol-Version": {v}, "Mcp-Method": {m.Method}}
	name := m.Params.Name
	if m.Method == "resources/read" {
		name = m.Params.URI
	}
	if name != nil && (m.Method == "tools/call" || m.Method == "prompts/get" || m.Method == "resources/read") {
		h.Set("Mcp-Name", headerValue(*name))
	}
	return h
}

// headerValue encodes s as SEP-2243 requires: base64 in =?base64?...?= when
// it isn't plain printable ASCII, has leading or trailing whitespace, or
// already looks encoded.
func headerValue(s string) string {
	plain := s == "" || (s[0] != ' ' && s[0] != '\t' && s[len(s)-1] != ' ' && s[len(s)-1] != '\t')
	for i := 0; plain && i < len(s); i++ {
		plain = s[i] >= 0x20 && s[i] <= 0x7e
	}
	if plain && !(strings.HasPrefix(s, "=?base64?") && strings.HasSuffix(s, "?=")) {
		return s
	}
	return "=?base64?" + base64.StdEncoding.EncodeToString([]byte(s)) + "?="
}

func (b *bridge) run(ctx context.Context, in io.Reader, out io.Writer) error {
	b.out = out
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	var wg sync.WaitGroup
	lines := make(chan []byte)
	go func() {
		defer close(lines)
		for sc.Scan() {
			if line := bytes.TrimSpace(sc.Bytes()); len(line) > 0 {
				lines <- append([]byte(nil), line...)
			}
		}
	}()
loop:
	for {
		var msg []byte
		select {
		case <-ctx.Done():
			break loop
		case m, ok := <-lines:
			if !ok {
				break loop
			}
			msg = m
		}
		var m rpcMsg
		if err := json.Unmarshal(msg, &m); err != nil {
			b.write([]byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"parse error"}}`))
			continue
		}
		switch {
		case m.Method == "initialize":
			b.initialize(ctx, msg, m.ID) // nothing else is valid until it answers
		case len(m.ID) == 0 || string(m.ID) == "null":
			b.forward(ctx, msg, nil) // notifications and responses keep their order
		default:
			wg.Add(1)
			go func() {
				defer wg.Done()
				b.forward(ctx, msg, m.ID)
			}()
		}
	}
	wg.Wait()
	b.end()
	return sc.Err()
}

// post sends one message with the session's headers.
func (b *bridge) post(ctx context.Context, msg []byte, session bool) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "POST", b.endpoint, bytes.NewReader(msg))
	if err != nil {
		return nil, err
	}
	for k, v := range b.header {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	b.mu.Lock()
	if session && b.session != "" {
		req.Header.Set("Mcp-Session-Id", b.session)
	}
	if b.protocol != "" {
		req.Header.Set("Mcp-Protocol-Version", b.protocol)
	}
	b.mu.Unlock()
	for k, v := range mcpHeaders(msg) {
		req.Header[k] = v
	}
	return b.http.Do(req)
}

// initialize forwards the client's initialize, remembering it and the
// session it opens.
func (b *bridge) initialize(ctx context.Context, msg []byte, id json.RawMessage) {
	b.mu.Lock()
	b.initReq, b.session, b.protocol = msg, "", ""
	b.mu.Unlock()
	res, err := b.post(ctx, msg, false)
	if err != nil {
		b.fail(id, err)
		return
	}
	msgs, err := b.read(res)
	if err != nil {
		b.fail(id, err)
		return
	}
	b.opened(res, msgs)
	for _, m := range msgs {
		b.write(m)
	}
}

// opened records the session and protocol version an initialize answer
// carries.
func (b *bridge) opened(res *http.Response, msgs [][]byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := res.Header.Get("Mcp-Session-Id"); s != "" {
		b.session = s
	}
	for _, m := range msgs {
		var r struct {
			Result struct {
				ProtocolVersion string `json:"protocolVersion"`
			} `json:"result"`
		}
		if json.Unmarshal(m, &r) == nil && r.Result.ProtocolVersion != "" {
			b.protocol = r.Result.ProtocolVersion
		}
	}
}

// forward relays one message and its answer; a forgotten session is opened
// again once and the message retried.
func (b *bridge) forward(ctx context.Context, msg []byte, id json.RawMessage) {
	b.mu.Lock()
	gen, had := b.gen, b.session != ""
	b.mu.Unlock()
	res, err := b.post(ctx, msg, true)
	if err == nil && res.StatusCode == http.StatusNotFound && had {
		res.Body.Close()
		if err = b.reinit(ctx, gen); err == nil {
			res, err = b.post(ctx, msg, true)
		}
	}
	if err != nil {
		b.fail(id, err)
		return
	}
	msgs, err := b.read(res)
	if err != nil {
		b.fail(id, err)
		return
	}
	for _, m := range msgs {
		b.write(m)
	}
}

// reinit opens a new session with the saved initialize request, unless
// another call already did since generation gen.
func (b *bridge) reinit(ctx context.Context, gen int) error {
	b.reinitMu.Lock()
	defer b.reinitMu.Unlock()
	b.mu.Lock()
	if b.gen != gen {
		b.mu.Unlock()
		return nil
	}
	initReq := b.initReq
	b.session, b.protocol = "", ""
	b.mu.Unlock()
	if initReq == nil {
		return errors.New("the session ended before it was initialized")
	}
	res, err := b.post(ctx, initReq, false)
	if err != nil {
		return err
	}
	msgs, err := b.read(res)
	if err != nil {
		return err
	}
	b.opened(res, msgs)
	res, err = b.post(ctx, []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`), true)
	if err != nil {
		return err
	}
	res.Body.Close()
	b.mu.Lock()
	b.gen++
	b.mu.Unlock()
	fmt.Fprintln(b.log, "qt mcp: the server had forgotten the session; opened a new one")
	return nil
}

// read returns the messages in a response: one JSON body, or each event
// of an SSE stream. An error status is an error.
func (b *bridge) read(res *http.Response) ([][]byte, error) {
	defer res.Body.Close()
	if res.StatusCode == http.StatusAccepted || res.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	if res.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return nil, fmt.Errorf("%s: %s", res.Status, strings.TrimSpace(string(raw)))
	}
	ct := res.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "text/event-stream") {
		var msgs [][]byte
		var data []string
		sc := bufio.NewScanner(res.Body)
		sc.Buffer(make([]byte, 64<<10), 16<<20)
		flush := func() {
			if len(data) > 0 {
				msgs = append(msgs, []byte(strings.Join(data, "\n")))
				data = nil
			}
		}
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				flush()
			case strings.HasPrefix(line, "data:"):
				data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
			}
		}
		flush()
		return msgs, sc.Err()
	}
	raw, err := io.ReadAll(res.Body)
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil, err
	}
	return [][]byte{raw}, nil
}

// write sends one message to the client on one line.
func (b *bridge) write(m []byte) {
	var buf bytes.Buffer
	if json.Compact(&buf, m) != nil {
		buf.Reset()
		buf.Write(bytes.ReplaceAll(m, []byte("\n"), nil))
	}
	buf.WriteByte('\n')
	b.outMu.Lock()
	defer b.outMu.Unlock()
	b.out.Write(buf.Bytes())
}

// fail answers a call the server couldn't with a JSON-RPC error (and logs
// anything else).
func (b *bridge) fail(id json.RawMessage, err error) {
	fmt.Fprintf(b.log, "qt mcp: %v\n", err)
	if len(id) == 0 || string(id) == "null" {
		return
	}
	msg, _ := json.Marshal("qt mcp: " + err.Error())
	b.write([]byte(`{"jsonrpc":"2.0","id":` + string(id) + `,"error":{"code":-32603,"message":` + string(msg) + `}}`))
}

// end closes the session on the server (best effort).
func (b *bridge) end() {
	b.mu.Lock()
	s := b.session
	b.mu.Unlock()
	if s == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "DELETE", b.endpoint, nil)
	if err != nil {
		return
	}
	for k, v := range b.header {
		req.Header[k] = v
	}
	req.Header.Set("Mcp-Session-Id", s)
	if res, err := b.http.Do(req); err == nil {
		res.Body.Close()
	}
}
