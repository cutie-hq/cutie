package client_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/api"
	"github.com/brendanstennett/quick-ticket/internal/client"
	"github.com/brendanstennett/quick-ticket/internal/control"
	"github.com/brendanstennett/quick-ticket/internal/engine"
	"github.com/brendanstennett/quick-ticket/internal/model"
	"github.com/brendanstennett/quick-ticket/internal/tenant"
)

// newServer is a workspace with project T and member agent-1 (seq 3: root
// joins on its first write, then project.created and member.added) and a
// write token for agent-1.
func newServer(t *testing.T) (*httptest.Server, *client.Client) {
	t.Helper()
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
	a := model.Actor{Workspace: w.ID, Name: "root", Scope: model.ScopeAdmin}
	if _, err := svc.Write(context.Background(), a, model.ScopeAdmin, "", func(tx *engine.Tx) (any, error) {
		tx.AddMember("agent-1")
		return tx.CreateProject(&engine.ProjectInput{Prefix: "T", Name: "T"})
	}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer((&api.Server{Svc: svc}).Handler())
	t.Cleanup(func() { srv.Close(); reg.Close(); ctl.Close() })
	return srv, client.New(srv.URL, tok)
}

// Follow reconnects after the connection drops and resumes from the last
// event it saw: no gap, no duplicate.
func TestFollowReconnects(t *testing.T) {
	srv, c := newServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got := make(chan uint64, 10)
	type result struct {
		cursor uint64
		known  bool
		err    error
	}
	done := make(chan result, 1)
	go func() {
		cur, known, err := c.Follow(ctx, url.Values{"since": {"3"}}, func(e client.Event) error {
			got <- e.Seq
			return nil
		})
		done <- result{cur, known, err}
	}()
	next := func(want uint64) {
		t.Helper()
		select {
		case s := <-got:
			if s != want {
				t.Fatalf("got seq %d, want %d", s, want)
			}
		case <-ctx.Done():
			t.Fatalf("no event %d", want)
		}
	}
	if _, err := c.Create(ctx, map[string]any{"title": "a"}); err != nil {
		t.Fatal(err)
	}
	next(4)
	srv.CloseClientConnections()
	// A fresh client: c's pooled connection may be one that was just closed.
	if _, err := client.New(c.BaseURL, c.Token).Create(ctx, map[string]any{"title": "b"}); err != nil {
		t.Fatal(err)
	}
	next(5)
	cancel()
	r := <-done
	if r.err != nil || !r.known || r.cursor != 5 {
		t.Fatalf("Follow returned %+v, want cursor 5", r)
	}
	select {
	case s := <-got:
		t.Fatalf("duplicate or extra event %d", s)
	default:
	}
}

// fn's error stops Follow at that event, and a cursor outside the server's
// history is cursor_reset at once, without retrying.
func TestFollowStops(t *testing.T) {
	_, c := newServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, title := range []string{"a", "b"} {
		if _, err := c.Create(ctx, map[string]any{"title": title}); err != nil {
			t.Fatal(err)
		}
	}
	stop := errors.New("stop")
	cur, known, err := c.Follow(ctx, url.Values{"since": {"1"}}, func(client.Event) error { return stop })
	if err != stop || !known || cur != 2 {
		t.Fatalf("stop: cursor %d known %v err %v, want 2 and stop", cur, known, err)
	}

	t0 := time.Now()
	cur, _, err = c.Follow(ctx, url.Values{"since": {"99"}}, func(client.Event) error { return nil })
	if client.Code(err) != model.CodeCursorReset || cur != 99 || time.Since(t0) > 2*time.Second {
		t.Fatalf("ahead of the log: cursor %d err %v after %s, want cursor_reset at once", cur, err, time.Since(t0))
	}
	if err := c.Watch(ctx, url.Values{"since": {"99"}}, func(client.Event) error { return nil }); client.Code(err) != model.CodeCursorReset {
		t.Fatalf("Watch: want cursor_reset, got %v", err)
	}
}

// NewUnix talks to a server on a Unix socket, sends its fixed headers and no
// bearer, and on a failed dial runs redial (which starts the server) and
// dials again.
func TestNewUnixRedials(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "s.sock")
	var got http.Header
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Write([]byte(`{"principal":"x"}`))
	})}
	t.Cleanup(func() { srv.Close() })
	redials := 0
	c := client.NewUnix(sock, func() error {
		redials++
		ln, err := net.Listen("unix", sock)
		if err != nil {
			return err
		}
		go srv.Serve(ln)
		return nil
	})
	c.Header = http.Header{"X-Qt-As": {"impl-1"}}
	var out struct{ Principal string }
	if err := c.Do(context.Background(), "GET", "/v1/me", nil, &out); err != nil || out.Principal != "x" {
		t.Fatalf("%v %+v", err, out)
	}
	if redials != 1 || got.Get("X-QT-As") != "impl-1" || got.Get("Authorization") != "" {
		t.Fatalf("redials %d, headers %v", redials, got)
	}
}

func TestMaskToken(t *testing.T) {
	for in, want := range map[string]string{
		"qt_abcdefghijklmnopqrstuvwxyz": "qt_abcd…wxyz",
		"qt_short":                      "qt_…",
		"nope":                          "…",
	} {
		if got := client.MaskToken(in); got != want {
			t.Errorf("MaskToken(%q) = %q, want %q", in, got, want)
		}
	}
}
