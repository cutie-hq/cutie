package api

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/model"
	"github.com/cutie-hq/cutie/internal/watch"
)

// snapshot returns the whole board at one cursor, for clients that keep it in
// memory and then follow /v1/ws from that cursor. Bodies are left out; fetch
// them per ticket.
func (s *Server) snapshot(w http.ResponseWriter, r *http.Request) error {
	a := actor(r)
	v, err := s.Svc.Read(r.Context(), a, func(st *engine.State) (any, error) { return st.Board(), nil })
	if err != nil {
		return err
	}
	name := a.Workspace
	if s.Svc.Ctl != nil {
		if ws, err := s.Svc.Ctl.Workspace(a.Workspace); err == nil {
			name = ws.Name
		}
	}
	out := snapshotResp{v.(*engine.Board), s.meOf(a, credential(r)), name, s.version()}
	writeJSONCompressed(w, r, out)
	return nil
}

// agentsPassed returns every identity's passed outcomes and the seq they
// are current at (T-203): the Agent View's scores, loaded when it opens
// rather than with every snapshot.
func (s *Server) agentsPassed(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Svc.Read(r.Context(), actor(r), func(st *engine.State) (any, error) { return st.Passed(), nil })
	if err != nil {
		return err
	}
	writeJSONCompressed(w, r, v)
	return nil
}

// writeJSONCompressed is writeJSON with gzip when the client accepts it:
// a 20k-ticket board is a few MB of JSON but compresses ~6×.
func writeJSONCompressed(w http.ResponseWriter, r *http.Request, v any) {
	if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		writeJSON(w, 200, v)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Encoding", "gzip")
	w.Header().Add("Vary", "Accept-Encoding")
	w.WriteHeader(200)
	gz, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
	enc := json.NewEncoder(gz)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	_ = gz.Close()
}

const (
	wsWriteTimeout = 10 * time.Second
	wsPingEvery    = 20 * time.Second
	wsAwaitCursor  = 3 * time.Second
	wsBatch        = 500

	// wsStatusReset closes a stream whose cursor no longer matches the
	// server's history; the client must reload its snapshot.
	wsStatusReset websocket.StatusCode = 4410
	// wsStatusUnauthorized closes a stream whose token was revoked.
	wsStatusUnauthorized websocket.StatusCode = 4401
)

// wsFrame is every message the server sends on /v1/ws.
type wsFrame struct {
	Type    string        `json:"type" enum:"hello,events,reset,error"`
	Cursor  uint64        `json:"cursor,omitempty"`
	Events  []model.Event `json:"events,omitempty"`
	Message string        `json:"message,omitempty"`
}

// ws streams committed events over a WebSocket: a hello carrying the
// starting cursor, then batches of events in order. Resume with
// ?since=<seq>&since_ts=<ts of that event>. The stream is one-way; anything
// the client sends is ignored.
func (s *Server) ws(w http.ResponseWriter, r *http.Request) error {
	// Browsers authenticate with the session cookie, so a cookie-authenticated
	// upgrade must come from this site (cross-site WebSocket hijacking).
	// Bearer clients are not browsers and have no ambient credentials.
	if viaCookie, _ := r.Context().Value(viaCookieKey).(bool); viaCookie && !sameOrigin(r) {
		return errCrossSite
	}
	a := actor(r)
	h, err := s.Svc.handle(r.Context(), a, model.ScopeRead)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	since, err := parseSince(q.Get("since"))
	if err != nil {
		return err
	}
	sinceTS, err := parseSinceTS(q.Get("since_ts"))
	if err != nil {
		return err
	}

	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true}) // origin checked above
	if err != nil {
		return nil // Accept has already written the response
	}
	defer c.CloseNow()
	ctx := c.CloseRead(r.Context())

	send := func(f wsFrame) error {
		b, err := json.Marshal(f)
		if err != nil {
			return err
		}
		wctx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
		defer cancel()
		return c.Write(wctx, websocket.MessageText, b)
	}

	cursor := h.Hub.Last()
	if since != nil {
		AwaitCursor(ctx, h.Hub, *since, wsAwaitCursor)
		if err := CheckCursor(ctx, h.Hub, *since, sinceTS); err != nil {
			me := AsModelError(err)
			if me.Code == model.CodeCursorReset {
				_ = send(wsFrame{Type: "reset", Message: me.Message})
				c.Close(wsStatusReset, "cursor reset")
				return nil
			}
			_ = send(wsFrame{Type: "error", Message: me.Message})
			c.Close(websocket.StatusInternalError, "cursor check failed")
			return nil
		}
		cursor = *since
	}

	h.Hub.Watching(1)
	defer h.Hub.Watching(-1)
	if send(wsFrame{Type: "hello", Cursor: cursor}) != nil {
		return nil
	}

	for {
		// The stream outlives the upgrade's auth check: re-check (cached) so
		// a revoked token or a signed-out session stops receiving events.
		if _, _, err := s.authenticate(r, true); err != nil {
			me := AsModelError(err)
			_ = send(wsFrame{Type: "error", Message: me.Message})
			c.Close(wsStatusUnauthorized, "unauthorized")
			return nil
		}
		evs, err := h.Hub.Since(ctx, cursor, wsBatch)
		if err != nil {
			return nil
		}
		if len(evs) > 0 {
			if send(wsFrame{Type: "events", Events: evs}) != nil {
				return nil // slow or gone: the client reconnects from its cursor
			}
			cursor = evs[len(evs)-1].Seq
			continue
		}
		wctx, cancel := context.WithTimeout(ctx, wsPingEvery)
		err = h.Hub.Wait(wctx, cursor)
		cancel()
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, watch.ErrClosed):
			// The workspace was unloaded; the next connection opens a fresh hub.
			c.Close(websocket.StatusServiceRestart, "workspace reloaded")
			return nil
		case err != nil: // idle: keep NATs and proxies from dropping us
			pctx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
			err := c.Ping(pctx)
			cancel()
			if err != nil {
				return nil
			}
		}
	}
}

// AwaitCursor waits up to max for the hub to commit through since. Reads
// (and so snapshots) can run one group commit ahead of durability; a client
// that resumes from such a cursor should wait for the commit, not be told
// its cursor is from the future.
func AwaitCursor(ctx context.Context, h *watch.Hub, since uint64, max time.Duration) {
	if since <= h.Last() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, max)
	defer cancel()
	for h.Last() < since {
		if err := h.Wait(ctx, h.Last()); err != nil {
			return
		}
	}
}
