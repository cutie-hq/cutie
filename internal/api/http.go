package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/engine"
	"github.com/brendanstennett/quick-ticket/internal/model"
	"github.com/brendanstennett/quick-ticket/internal/watch"
)

const maxBodyBytes = 4 << 20

type ctxKey int

const (
	actorKey ctxKey = iota
	viaCookieKey
)

// ActorFrom returns the authenticated actor for a request.
func ActorFrom(ctx context.Context) (model.Actor, bool) {
	a, ok := ctx.Value(actorKey).(model.Actor)
	return a, ok
}

// Metrics is the instrumentation hook used by the HTTP layer.
type Metrics interface {
	ObserveRequest(route string, status int, d time.Duration)
}

type Server struct {
	Svc     *Service
	Log     *slog.Logger
	Metrics Metrics
	// MCP, when set, is mounted at /mcp behind the same auth.
	MCP http.Handler
	// UI, when set, serves the web admin for every non-API GET.
	UI http.Handler
}

// Handler returns the public API handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	route := func(pattern string, h func(w http.ResponseWriter, r *http.Request) error) {
		mux.Handle(pattern, s.instrument(pattern, s.auth(h)))
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })

	mux.Handle("POST /v1/session", s.instrument("POST /v1/session", http.HandlerFunc(s.createSession)))
	mux.Handle("DELETE /v1/session", s.instrument("DELETE /v1/session", http.HandlerFunc(s.deleteSession)))
	route("GET /v1/me", s.me)
	route("GET /v1/snapshot", s.snapshot)
	route("GET /v1/ws", s.ws)
	route("GET /v1/vocabulary", s.vocabulary)

	route("POST /v1/claim", s.claim)
	route("POST /v1/tickets", s.create)
	route("GET /v1/tickets", s.query)
	route("GET /v1/tickets/{id}", s.get)
	route("PATCH /v1/tickets/{id}", s.update)
	route("POST /v1/tickets/{id}/heartbeat", s.heartbeat)
	route("POST /v1/tickets/{id}/release", s.release)
	route("POST /v1/tickets/{id}/advance", s.advance)
	route("POST /v1/tickets/{id}/complete", s.complete)
	route("GET /v1/tickets/{id}/comments", s.listComments)
	route("GET /v1/tickets/{id}/history", s.history)
	route("GET /v1/stats", s.stats)
	route("POST /v1/tickets/{id}/comments", s.addComment)
	route("POST /v1/batch", s.batch)
	route("GET /v1/plan/{id}", s.plan)

	route("GET /v1/changes", s.changes)
	route("GET /v1/watch", s.watch)

	route("GET /v1/statuses", s.getStatuses)
	route("PUT /v1/statuses", s.putStatuses)
	route("GET /v1/labels", s.getLabels)
	route("POST /v1/labels", s.postLabels)
	route("GET /v1/settings", s.getSettings)
	route("PATCH /v1/settings", s.patchSettings)

	route("GET /v1/tokens", s.listTokens)
	route("POST /v1/tokens", s.createToken)
	route("DELETE /v1/tokens/{id}", s.revokeToken)

	if s.MCP != nil {
		mcp := s.instrument("/mcp", s.authHTTP(s.MCP))
		mux.Handle("/mcp", mcp)
		mux.Handle("/mcp/", mcp)
	}
	notFound := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, model.NotFound("no route %s %s", r.Method, r.URL.Path))
	})
	mux.Handle("/", s.instrument("notfound", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Everything outside the API is the web UI (when mounted).
		api := strings.HasPrefix(r.URL.Path, "/v1/") || r.URL.Path == "/v1" || strings.HasPrefix(r.URL.Path, "/mcp")
		if s.UI != nil && !api && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			s.UI.ServeHTTP(w, r)
			return
		}
		notFound(w, r)
	})))
	return mux
}

// --- middleware -----------------------------------------------------------

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Hijack lets the WebSocket upgrade take over the connection.
func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("connection cannot be hijacked")
	}
	if w.status == 0 {
		w.status = http.StatusSwitchingProtocols
	}
	return h.Hijack()
}

func (s *Server) instrument(route string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		d := time.Since(start)
		if s.Metrics != nil {
			s.Metrics.ObserveRequest(route, sw.status, d)
		}
		if s.Log != nil && s.Log.Enabled(r.Context(), slog.LevelDebug) {
			s.Log.Debug("request", "method", r.Method, "path", r.URL.Path, "status", sw.status, "took", d)
		}
	})
}

// SessionCookie carries a browser's token. It holds the token itself (no
// server-side session state), is HttpOnly so scripts never see it, and is
// SameSite=Strict.
const SessionCookie = "qt_session"

// authenticate resolves the request's token: the Authorization header, or —
// when allowCookie — the session cookie. viaCookie reports which, because
// cookie-authenticated requests need cross-site protection that bearer
// requests do not.
func (s *Server) authenticate(r *http.Request, allowCookie bool) (a model.Actor, viaCookie bool, err error) {
	if h := r.Header.Get("Authorization"); h != "" {
		tok, ok := strings.CutPrefix(h, "Bearer ")
		if !ok || strings.TrimSpace(tok) == "" {
			return model.Actor{}, false, model.Errf(model.CodeUnauthorized, "malformed Authorization header").WithHint("send Authorization: Bearer qt_…")
		}
		a, err = s.Svc.Ctl.Authenticate(strings.TrimSpace(tok))
		return a, false, err
	}
	if allowCookie {
		if c, err := r.Cookie(SessionCookie); err == nil && c.Value != "" {
			a, err = s.Svc.Ctl.Authenticate(c.Value)
			return a, true, err
		}
	}
	return model.Actor{}, false, model.Errf(model.CodeUnauthorized, "missing bearer token").WithHint("send Authorization: Bearer qt_…")
}

// sameOrigin reports whether a browser request came from this site. Fetch
// metadata is authoritative when present (it survives dev proxies that
// rewrite Host); otherwise Origin must match Host.
func sameOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
		return site == "same-origin"
	}
	o := r.Header.Get("Origin")
	if o == "" {
		return false
	}
	u, err := url.Parse(o)
	return err == nil && u.Host == r.Host
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

var errCrossSite = model.Forbidden("cross-site request refused").WithHint("cookie-authenticated writes must come from the quick-ticket web UI")

func (s *Server) auth(h func(w http.ResponseWriter, r *http.Request) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, viaCookie, err := s.authenticate(r, true)
		if err != nil {
			writeErr(w, err)
			return
		}
		if viaCookie && !safeMethod(r.Method) && !sameOrigin(r) {
			writeErr(w, errCrossSite)
			return
		}
		ctx := context.WithValue(r.Context(), actorKey, a)
		ctx = context.WithValue(ctx, viaCookieKey, viaCookie)
		r = r.WithContext(ctx)
		if err := h(w, r); err != nil {
			writeErr(w, err)
		}
	})
}

// authHTTP guards non-browser surfaces (MCP): bearer tokens only.
func (s *Server) authHTTP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, _, err := s.authenticate(r, false)
		if err != nil {
			writeErr(w, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), actorKey, a)))
	})
}

// createSession exchanges a token for the session cookie the web UI uses.
func (s *Server) createSession(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		writeErr(w, errCrossSite)
		return
	}
	var in struct {
		Token string `json:"token"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	a, err := s.Svc.Ctl.Authenticate(strings.TrimSpace(in.Token))
	if err != nil {
		writeErr(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: strings.TrimSpace(in.Token), Path: "/",
		MaxAge: 30 * 24 * 3600, HttpOnly: true, SameSite: http.SameSiteStrictMode,
		Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
	})
	writeJSON(w, 200, s.Svc.Me(a))
}

func (s *Server) deleteSession(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		writeErr(w, errCrossSite)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	w.WriteHeader(http.StatusNoContent)
}

// --- encoding -------------------------------------------------------------

func httpStatus(code string) int {
	switch code {
	case model.CodeInvalid:
		return http.StatusBadRequest
	case model.CodeUnknownLabel:
		return http.StatusUnprocessableEntity
	case model.CodeNotFound:
		return http.StatusNotFound
	case model.CodeConflict, model.CodeCycle, model.CodeLeaseHeld:
		return http.StatusConflict
	case model.CodeForbidden:
		return http.StatusForbidden
	case model.CodeUnauthorized:
		return http.StatusUnauthorized
	case model.CodeUnavailable:
		return http.StatusServiceUnavailable
	case model.CodeCursorReset:
		return http.StatusGone
	}
	return http.StatusInternalServerError
}

// AsModelError converts any error into the API error shape.
func AsModelError(err error) *model.Error {
	var me *model.Error
	if errors.As(err, &me) {
		return me
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return model.Errf(model.CodeUnavailable, "request cancelled or timed out")
	}
	return model.Errf(model.CodeInternal, "internal error")
}

func writeErr(w http.ResponseWriter, err error) {
	me := AsModelError(err)
	if me.Code == model.CodeInternal {
		slog.Error("internal error", "err", err)
	}
	writeJSON(w, httpStatus(me.Code), map[string]any{"error": me})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		http.Error(w, `{"error":{"code":"internal","message":"encode"}}`, 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}

func writeResult(w http.ResponseWriter, status int, r engine.Result) {
	if r.Replay != nil {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Idempotent-Replay", "true")
		w.WriteHeader(status)
		w.Write(r.Replay)
		w.Write([]byte("\n"))
		return
	}
	writeJSON(w, status, r.Value)
}

// decode reads a JSON body strictly: unknown fields are errors, which
// catches agent typos like "depends" for "depends_on".
func decode(r *http.Request, v any) error {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		return model.Invalid("read body: %v", err)
	}
	if len(body) > maxBodyBytes {
		return model.Invalid("body larger than %d bytes", maxBodyBytes)
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return model.Invalid("invalid JSON body: %v", err)
	}
	return nil
}

func actor(r *http.Request) model.Actor {
	a, _ := ActorFrom(r.Context())
	return a
}

// idem scopes the client's Idempotency-Key to this method and path, so a
// key reused on a different operation is a new request, not a replay of
// an unrelated response.
func idem(r *http.Request) string {
	k := r.Header.Get("Idempotency-Key")
	if k == "" {
		return ""
	}
	if len(k) > 200 {
		k = k[:200]
	}
	return r.Method + " " + r.URL.Path + "\x00" + k
}

func pathID(r *http.Request) (uint32, error) { return model.ParseID(r.PathValue("id")) }

func ifVersion(r *http.Request, body *uint64) (*uint64, error) {
	if body != nil {
		return body, nil
	}
	h := strings.Trim(r.Header.Get("If-Match"), `"W/ `)
	if h == "" {
		return nil, nil
	}
	v, err := strconv.ParseUint(h, 10, 64)
	if err != nil {
		return nil, model.Invalid("If-Match must be a ticket version number")
	}
	return &v, nil
}

func list(q []string) []string {
	var out []string
	for _, v := range q {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

// --- handlers -------------------------------------------------------------

func (s *Server) me(w http.ResponseWriter, r *http.Request) error {
	writeJSON(w, 200, s.Svc.Me(actor(r)))
	return nil
}

func (s *Server) vocabulary(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Svc.Vocabulary(r.Context(), actor(r))
	if err != nil {
		return err
	}
	writeJSON(w, 200, v)
	return nil
}

type claimReq struct {
	engine.ClaimInput
	TTL json.RawMessage `json:"ttl,omitempty"`
}

func (s *Server) claim(w http.ResponseWriter, r *http.Request) error {
	var in claimReq
	if err := decode(r, &in); err != nil {
		return err
	}
	ttl, err := engine.ParseTTL(in.TTL)
	if err != nil {
		return err
	}
	in.ClaimInput.TTL = ttl
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeWrite, idem(r), func(tx *engine.Tx) (any, error) {
		return tx.Claim(&in.ClaimInput)
	})
	if err != nil {
		return err
	}
	writeResult(w, 200, res)
	return nil
}

func (s *Server) create(w http.ResponseWriter, r *http.Request) error {
	var in engine.CreateInput
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.Ref != "" {
		return model.Invalid("ref is only valid inside /v1/batch")
	}
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeWrite, idem(r), func(tx *engine.Tx) (any, error) {
		return tx.Create(&in)
	})
	if err != nil {
		return err
	}
	writeResult(w, 201, res)
	return nil
}

func (s *Server) get(w http.ResponseWriter, r *http.Request) error {
	n, err := pathID(r)
	if err != nil {
		return err
	}
	f, err := engine.ParseFields(r.URL.Query().Get("fields"))
	if err != nil {
		return err
	}
	v, err := s.Svc.Get(r.Context(), actor(r), n, f)
	if err != nil {
		return err
	}
	w.Header().Set("ETag", strconv.FormatUint(v.Version, 10))
	writeJSON(w, 200, v)
	return nil
}

// ParseQuery builds query params from URL values.
func ParseQuery(v url.Values) (*QueryParams, error) {
	q, text, err := engine.ParseQueryValues(v)
	if err != nil {
		return nil, err
	}
	return &QueryParams{Query: *q, Text: text}, nil
}

func (s *Server) query(w http.ResponseWriter, r *http.Request) error {
	q, err := ParseQuery(r.URL.Query())
	if err != nil {
		return err
	}
	res, err := s.Svc.Query(r.Context(), actor(r), q)
	if err != nil {
		return err
	}
	writeJSON(w, 200, res)
	return nil
}

func (s *Server) update(w http.ResponseWriter, r *http.Request) error {
	n, err := pathID(r)
	if err != nil {
		return err
	}
	var in engine.UpdateInput
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.IfVersion, err = ifVersion(r, in.IfVersion); err != nil {
		return err
	}
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeWrite, idem(r), func(tx *engine.Tx) (any, error) {
		return tx.Update(n, &in)
	})
	if err != nil {
		return err
	}
	writeResult(w, 200, res)
	return nil
}

func (s *Server) heartbeat(w http.ResponseWriter, r *http.Request) error {
	n, err := pathID(r)
	if err != nil {
		return err
	}
	var in struct {
		TTL json.RawMessage `json:"ttl,omitempty"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	ttl, err := engine.ParseTTL(in.TTL)
	if err != nil {
		return err
	}
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeWrite, idem(r), func(tx *engine.Tx) (any, error) {
		return tx.Heartbeat(n, ttl)
	})
	if err != nil {
		return err
	}
	writeResult(w, 200, res)
	return nil
}

func (s *Server) release(w http.ResponseWriter, r *http.Request) error {
	n, err := pathID(r)
	if err != nil {
		return err
	}
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeWrite, idem(r), func(tx *engine.Tx) (any, error) {
		return tx.Release(n)
	})
	if err != nil {
		return err
	}
	writeResult(w, 200, res)
	return nil
}

type transitionReq struct {
	IfVersion *uint64 `json:"if_version,omitempty"`
}

func (s *Server) transition(w http.ResponseWriter, r *http.Request, fn func(tx *engine.Tx, n uint32, v *uint64) (*engine.WriteResult, error)) error {
	n, err := pathID(r)
	if err != nil {
		return err
	}
	var in transitionReq
	if err := decode(r, &in); err != nil {
		return err
	}
	v, err := ifVersion(r, in.IfVersion)
	if err != nil {
		return err
	}
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeWrite, idem(r), func(tx *engine.Tx) (any, error) {
		return fn(tx, n, v)
	})
	if err != nil {
		return err
	}
	writeResult(w, 200, res)
	return nil
}

func (s *Server) advance(w http.ResponseWriter, r *http.Request) error {
	return s.transition(w, r, (*engine.Tx).Advance)
}

func (s *Server) complete(w http.ResponseWriter, r *http.Request) error {
	return s.transition(w, r, (*engine.Tx).Complete)
}

func (s *Server) listComments(w http.ResponseWriter, r *http.Request) error {
	n, err := pathID(r)
	if err != nil {
		return err
	}
	cs, err := s.Svc.Comments(r.Context(), actor(r), n)
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"comments": cs})
	return nil
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) error {
	n, err := pathID(r)
	if err != nil {
		return err
	}
	since, err := parseSince(r.URL.Query().Get("since"))
	if err != nil {
		return err
	}
	var after uint64
	if since != nil {
		after = *since
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	h, err := s.Svc.History(r.Context(), actor(r), n, after, limit)
	if err != nil {
		return err
	}
	writeJSON(w, 200, h)
	return nil
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) error {
	st, err := s.Svc.Stats(r.Context(), actor(r))
	if err != nil {
		return err
	}
	writeJSON(w, 200, st)
	return nil
}

func (s *Server) addComment(w http.ResponseWriter, r *http.Request) error {
	n, err := pathID(r)
	if err != nil {
		return err
	}
	var in struct {
		Body string `json:"body"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeWrite, idem(r), func(tx *engine.Tx) (any, error) {
		return tx.Comment(n, in.Body)
	})
	if err != nil {
		return err
	}
	writeResult(w, 201, res)
	return nil
}

func (s *Server) batch(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Ops []engine.BatchOp `json:"ops"`
	}
	// BatchOp decodes each op itself, so unknown top-level fields are the
	// only strictness we can apply here.
	if err := decode(r, &in); err != nil {
		return err
	}
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeWrite, idem(r), func(tx *engine.Tx) (any, error) {
		return tx.Batch(in.Ops)
	})
	if err != nil {
		return err
	}
	writeResult(w, 200, res)
	return nil
}

func (s *Server) plan(w http.ResponseWriter, r *http.Request) error {
	n, err := pathID(r)
	if err != nil {
		return err
	}
	p, err := s.Svc.Read(r.Context(), actor(r), func(st *engine.State) (any, error) { return st.Plan(n) })
	if err != nil {
		return err
	}
	writeJSON(w, 200, p)
	return nil
}

// ParseFilter builds a watch filter from types=…&ids=….
func ParseFilter(v map[string][]string) (*watch.Filter, error) {
	f := &watch.Filter{}
	for _, t := range list(v["types"]) {
		if f.Types == nil {
			f.Types = map[string]bool{}
		}
		f.Types[t] = true
	}
	for _, id := range list(v["ids"]) {
		n, err := model.ParseID(id)
		if err != nil {
			return nil, err
		}
		if f.Tickets == nil {
			f.Tickets = map[uint32]bool{}
		}
		f.Tickets[n] = true
	}
	return f, nil
}

func parseSince(s string) (*uint64, error) {
	if s == "" {
		return nil, nil
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return nil, model.Invalid("since must be a cursor number")
	}
	return &v, nil
}

func parseSinceTS(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, model.Invalid("since_ts must be the RFC 3339 cursor_ts from a previous response")
	}
	return t, nil
}

func (s *Server) changes(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	since, err := parseSince(q.Get("since"))
	if err != nil {
		return err
	}
	sinceTS, err := parseSinceTS(q.Get("since_ts"))
	if err != nil {
		return err
	}
	var wait time.Duration
	if ws := q.Get("wait"); ws != "" {
		if wait, err = time.ParseDuration(ws); err != nil {
			secs, err2 := strconv.Atoi(ws)
			if err2 != nil {
				return model.Invalid("wait must be a duration like 30s")
			}
			wait = time.Duration(secs) * time.Second
		}
	}
	f, err := ParseFilter(q)
	if err != nil {
		return err
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	res, err := s.Svc.Changes(r.Context(), actor(r), since, sinceTS, wait, f, limit)
	if err != nil {
		return err
	}
	writeJSON(w, 200, res)
	return nil
}

// watch streams committed events as Server-Sent Events. Resume with
// ?since=<cursor> or the Last-Event-ID header; without either, only new
// events are sent.
func (s *Server) watch(w http.ResponseWriter, r *http.Request) error {
	a := actor(r)
	h, err := s.Svc.handle(r.Context(), a, model.ScopeRead)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	sinceStr := q.Get("since")
	if sinceStr == "" {
		sinceStr = r.Header.Get("Last-Event-ID")
	}
	since, err := parseSince(sinceStr)
	if err != nil {
		return err
	}
	f, err := ParseFilter(q)
	if err != nil {
		return err
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		return model.Errf(model.CodeInternal, "streaming unsupported")
	}
	cursor := h.Hub.Last()
	if since != nil {
		sinceTS, err := parseSinceTS(q.Get("since_ts"))
		if err != nil {
			return err
		}
		if err := CheckCursor(r.Context(), h.Hub, *since, sinceTS); err != nil {
			return err
		}
		cursor = *since
	}
	h.Hub.Watching(1)
	defer h.Hub.Watching(-1)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	fmt.Fprintf(w, ": cursor %d\n\n", cursor)
	flusher.Flush()

	ctx := r.Context()
	keepalive := 15 * time.Second
	for {
		evs, err := h.Hub.Since(ctx, cursor, 500)
		if err != nil {
			return nil // headers already sent; client will reconnect
		}
		for i := range evs {
			e := &evs[i]
			cursor = e.Seq
			if !f.Match(e) {
				continue
			}
			b, _ := json.Marshal(e)
			fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", e.Seq, e.Type, b)
		}
		if len(evs) > 0 {
			flusher.Flush()
			continue
		}
		wctx, cancel := context.WithTimeout(ctx, keepalive)
		err = h.Hub.Wait(wctx, cursor)
		cancel()
		if ctx.Err() != nil || errors.Is(err, watch.ErrClosed) {
			return nil // workspace unloaded: the client reconnects to the new one
		}
		if err != nil { // keepalive tick
			fmt.Fprintf(w, ": keepalive %d\n\n", cursor)
			flusher.Flush()
		}
	}
}

func (s *Server) getStatuses(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Svc.Read(r.Context(), actor(r), func(st *engine.State) (any, error) {
		return map[string]any{"statuses": st.Statuses()}, nil
	})
	if err != nil {
		return err
	}
	writeJSON(w, 200, v)
	return nil
}

func (s *Server) putStatuses(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Statuses []engine.StatusInput `json:"statuses"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeAdmin, idem(r), func(tx *engine.Tx) (any, error) {
		sts, err := tx.SetStatuses(in.Statuses)
		if err != nil {
			return nil, err
		}
		return map[string]any{"statuses": sts}, nil
	})
	if err != nil {
		return err
	}
	writeResult(w, 200, res)
	return nil
}

func (s *Server) getLabels(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Svc.Read(r.Context(), actor(r), func(st *engine.State) (any, error) {
		return map[string]any{"labels": st.Labels()}, nil
	})
	if err != nil {
		return err
	}
	writeJSON(w, 200, v)
	return nil
}

func (s *Server) postLabels(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Labels []string `json:"labels"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeAdmin, idem(r), func(tx *engine.Tx) (any, error) {
		created, err := tx.CreateLabels(in.Labels)
		if err != nil {
			return nil, err
		}
		if created == nil {
			created = []string{}
		}
		return map[string]any{"created": created}, nil
	})
	if err != nil {
		return err
	}
	writeResult(w, 200, res)
	return nil
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Svc.Read(r.Context(), actor(r), func(st *engine.State) (any, error) { return st.Settings(), nil })
	if err != nil {
		return err
	}
	writeJSON(w, 200, v)
	return nil
}

func (s *Server) patchSettings(w http.ResponseWriter, r *http.Request) error {
	var in engine.SettingsInput
	if err := decode(r, &in); err != nil {
		return err
	}
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeAdmin, idem(r), func(tx *engine.Tx) (any, error) {
		return tx.UpdateSettings(&in)
	})
	if err != nil {
		return err
	}
	writeResult(w, 200, res)
	return nil
}

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request) error {
	a := actor(r)
	if !a.Can(model.ScopeAdmin) {
		return model.Forbidden("listing tokens needs admin scope")
	}
	ts, err := s.Svc.Ctl.Tokens(a.Workspace)
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"tokens": ts})
	return nil
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request) error {
	a := actor(r)
	if !a.Can(model.ScopeAdmin) {
		return model.Forbidden("creating tokens needs admin scope")
	}
	var in struct {
		Principal string `json:"principal"`
		Scope     string `json:"scope"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	sc, err := model.ParseScope(in.Scope)
	if err != nil {
		return err
	}
	raw, info, err := s.Svc.Ctl.CreateToken(a.Workspace, in.Principal, sc)
	if err != nil {
		return err
	}
	writeJSON(w, 201, map[string]any{"token": raw, "info": info})
	return nil
}

func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request) error {
	a := actor(r)
	if !a.Can(model.ScopeAdmin) {
		return model.Forbidden("revoking tokens needs admin scope")
	}
	if err := s.Svc.Ctl.RevokeToken(a.Workspace, r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
