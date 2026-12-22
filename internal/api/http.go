package api

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/model"
	"github.com/cutie-hq/cutie/internal/store"
	"github.com/cutie-hq/cutie/internal/watch"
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
	// Version is the build (short git commit, or "dev"), reported by
	// /v1/snapshot and as X-Cutie-Version.
	Version string
	// OIDC, when set, turns on sign-in through an OpenID Connect provider.
	OIDC *OIDCConfig
	// CIIssuers are self-hosted CI issuers (e.g. a GitLab instance) that
	// trust policies may name, besides DefaultCIIssuers (T-133).
	CIIssuers []string
	// InsecureTokenMinting lets a token, or a browser signed in with one,
	// mint and rotate tokens and approve device sign-ins and MCP clients
	// (qt serve --insecure-token-minting). Off, only an OIDC session does
	// (T-169). mintOwner is the only place it is read.
	InsecureTokenMinting bool
	// TrustedProxy trusts the last X-Forwarded-For hop as the client's
	// address (qt serve --trusted-proxy), for a server behind a reverse
	// proxy that sets it. Off, the connection's address is used, so a
	// client can't choose the address a device approval shows (T-213).
	TrustedProxy bool

	oidc   *oidcAuth
	ci     *ciIssuers
	ciOnce sync.Once
}

// Handler returns the public API handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })
	mux.Handle("GET /v1/openapi.json", s.instrument("GET /v1/openapi.json", http.HandlerFunc(s.serveOpenAPI)))
	// Browser redirects, not JSON API calls: outside the route table.
	if s.OIDC != nil && s.oidc == nil {
		s.oidc = &oidcAuth{cfg: *s.OIDC}
		if s.oidc.cfg.Name == "" {
			s.oidc.cfg.Name = "single sign-on"
		}
	}
	mux.Handle("GET "+oidcLoginPath, s.instrument("GET "+oidcLoginPath, http.HandlerFunc(s.oidcLogin)))
	mux.Handle("GET "+oidcCallbackPath, s.instrument("GET "+oidcCallbackPath, http.HandlerFunc(s.oidcCallback)))
	for _, rt := range s.routes() {
		h := s.auth(rt.scope(), rt.ScopeHint, strictQuery(&rt))
		if rt.Public {
			h = unauthenticated(strictQuery(&rt))
		}
		mux.Handle(rt.pattern(), s.instrument(rt.pattern(), h))
	}

	if s.MCP != nil {
		mcp := s.instrument("/mcp", s.authHTTP(capBody(s.MCP)))
		mux.Handle("/mcp", mcp)
		mux.Handle("/mcp/", mcp)
		if s.oauthOffered() {
			s.mountOAuth(mux)
		}
	}
	notFound := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, model.NotFound("no route %s %s", r.Method, r.URL.Path))
	})
	mux.Handle("/", s.instrument("notfound", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Everything outside the API is the web UI (when mounted).
		// /.well-known/ is the API's: without MCP OAuth (oauthOffered) its
		// metadata paths are a JSON 404, not the app's HTML.
		api := strings.HasPrefix(r.URL.Path, "/v1/") || r.URL.Path == "/v1" || strings.HasPrefix(r.URL.Path, "/mcp") ||
			strings.HasPrefix(r.URL.Path, "/.well-known/")
		if s.UI != nil && !api && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			s.UI.ServeHTTP(w, r)
			return
		}
		notFound(w, r)
	})))
	// Server-wide middleware, outermost first: each wraps every response
	// the mux sends, whatever the route. Per-route wrappers (instrument,
	// auth, strictQuery, capBody) are applied above, route by route.
	return chain(mux,
		hsts, // Strict-Transport-Security on secure requests (T-210)
	)
}

// chain wraps h in mw, outermost first: chain(h, a, b) is a(b(h)).
func chain(h http.Handler, mw ...func(http.Handler) http.Handler) http.Handler {
	for i := len(mw) - 1; i >= 0; i-- {
		h = mw[i](h)
	}
	return h
}

// hstsValue is the Strict-Transport-Security header qt serve sends (T-210):
// a year, with no includeSubDomains or preload, because the app can't know
// what else lives under its domain.
const hstsValue = "max-age=31536000"

// hsts sends Strict-Transport-Security on every response to a secure
// request (TLS, or a proxy's X-Forwarded-Proto: https), so no proxy has to
// add the header itself. Plain HTTP gets nothing (browsers ignore it
// there), and neither does localhost or an IP address: HSTS covers a host
// on every port, so it would force HTTPS on every other app a developer
// serves there.
func hsts(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if secure(r) && hstsHost(r.Host) {
			w.Header().Set("Strict-Transport-Security", hstsValue)
		}
		next.ServeHTTP(w, r)
	})
}

// hstsHost: a request Host that HSTS may pin, a domain name other than
// localhost and its subdomains (which browsers resolve to loopback).
func hstsHost(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	return host != "" && net.ParseIP(host) == nil &&
		host != "localhost" && !strings.HasSuffix(host, ".localhost")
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

// SessionCookie carries a browser's session id (control.SessionPrefix),
// never a token. It is HttpOnly so scripts never see it, and SameSite=Strict.
const SessionCookie = "cutie_session"

// setSessionCookie signs the browser in with a session id.
func setSessionCookie(w http.ResponseWriter, r *http.Request, raw string) {
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: raw, Path: "/",
		MaxAge: int(control.SessionTTL / time.Second), HttpOnly: true, SameSite: http.SameSiteStrictMode,
		Secure: secure(r),
	})
}

// secure: the browser reached us over TLS (directly or via a proxy).
func secure(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

// authenticate resolves the request's token: the Authorization header, or —
// when allowCookie — the session cookie. viaCookie reports which, because
// cookie-authenticated requests need cross-site protection that bearer
// requests do not.
func (s *Server) authenticate(r *http.Request, allowCookie bool) (a model.Actor, viaCookie bool, err error) {
	if a, ok := localActor(r); ok {
		return a, false, nil
	}
	if h := r.Header.Get("Authorization"); h != "" {
		tok, ok := strings.CutPrefix(h, "Bearer ")
		if !ok || strings.TrimSpace(tok) == "" {
			return model.Actor{}, false, model.Errf(model.CodeUnauthorized, "malformed Authorization header").WithHint("send Authorization: Bearer cutie_...")
		}
		a, err = s.Svc.Ctl.Authenticate(strings.TrimSpace(tok))
		return a, false, err
	}
	if allowCookie {
		if c, err := r.Cookie(SessionCookie); err == nil && c.Value != "" {
			a, err = s.Svc.Ctl.AuthenticateSession(c.Value)
			return a, true, err
		}
	}
	return model.Actor{}, false, model.Errf(model.CodeUnauthorized, "missing bearer token").WithHint("send Authorization: Bearer cutie_...")
}

// credential is the raw secret an authenticated request came with: the
// session id when auth took the cookie, else the bearer token.
func credential(r *http.Request) string {
	if via, _ := r.Context().Value(viaCookieKey).(bool); via {
		if c, err := r.Cookie(SessionCookie); err == nil {
			return c.Value
		}
		return ""
	}
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return strings.TrimSpace(tok)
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

var errCrossSite = model.Forbidden("cross-site request refused").WithHint("cookie-authenticated writes must come from the cutie web UI")

// auth authenticates the request and checks the route's scope before the
// handler runs.
func (s *Server) auth(need model.Scope, hint string, h func(w http.ResponseWriter, r *http.Request) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, viaCookie, err := s.authenticate(r, true)
		if err != nil {
			writeErr(w, err)
			return
		}
		if !a.Can(need) {
			e := model.Forbidden("token scope %q cannot do this (needs %q)", a.Scope, need)
			if hint != "" {
				e = e.WithHint(hint)
			}
			writeErr(w, e)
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

func unauthenticated(h func(w http.ResponseWriter, r *http.Request) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := h(w, r); err != nil {
			writeErr(w, err)
		}
	})
}

// strictQuery rejects a query string url.ParseQuery can't decode (a bad
// escape, a ; separator). r.URL.Query() would drop those pairs, so a typo'd
// filter would silently widen the result (T-51). For the same reason it
// rejects a parameter the route doesn't declare (labels= for label=),
// unless the route is LooseQuery (T-229).
func strictQuery(rt *route) func(w http.ResponseWriter, r *http.Request) error {
	h, known, loose := rt.Handler, rt.queryNames(), rt.LooseQuery
	hint := "this route takes no query parameters"
	if len(known) > 0 {
		hint = "known: " + strings.Join(known, ", ")
	}
	return func(w http.ResponseWriter, r *http.Request) error {
		q, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			return model.Invalid("malformed query: %v", err).WithHint("percent-encode values (%25 for %) and separate pairs with &")
		}
		if !loose {
			var unknown []string
			for k := range q {
				if !slices.Contains(known, k) {
					unknown = append(unknown, k)
				}
			}
			if len(unknown) > 0 {
				return model.Invalid("unknown query parameter %q", slices.Min(unknown)).WithHint(hint)
			}
		}
		return h(w, r)
	}
}

// authHTTP guards non-browser surfaces (MCP): bearer tokens only. A 401
// says where an MCP client gets a token (T-117).
func (s *Server) authHTTP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, _, err := s.authenticate(r, false)
		if err != nil {
			if AsModelError(err).Code == model.CodeUnauthorized && s.oauthOffered() {
				w.Header().Set("WWW-Authenticate", challenge(r))
			}
			writeErr(w, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), actorKey, a)))
	})
}

// capBody bounds a request body the way decode bounds /v1 bodies: a declared
// oversize body is refused unread with the same error, and anything else is
// cut off at the cap (the handler's read then fails).
func capBody(next http.Handler) http.Handler {
	capped := http.MaxBytesHandler(next, maxBodyBytes)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > maxBodyBytes {
			writeErr(w, model.Invalid("request body larger than %d bytes", maxBodyBytes))
			return
		}
		capped.ServeHTTP(w, r)
	})
}

// createSession exchanges a token for a session; the cookie carries the
// session id, not the token.
func (s *Server) createSession(w http.ResponseWriter, r *http.Request) error {
	if !sameOrigin(r) {
		return errCrossSite
	}
	var in sessionReq
	if err := decode(r, &in); err != nil {
		return err
	}
	ctl, err := s.ctl()
	if err != nil {
		return err
	}
	raw, a, err := ctl.SessionFromToken(strings.TrimSpace(in.Token))
	if err != nil {
		return err
	}
	setSessionCookie(w, r, raw)
	writeJSON(w, 200, s.meOf(a, raw))
	return nil
}

func (s *Server) deleteSession(w http.ResponseWriter, r *http.Request) error {
	if !sameOrigin(r) {
		return errCrossSite
	}
	if err := decode(r, &struct{}{}); err != nil {
		return err
	}
	// Signing out ends the session on the server, not just in this browser.
	if c, err := r.Cookie(SessionCookie); err == nil && s.Svc.Ctl != nil {
		if err := s.Svc.Ctl.DeleteSession(c.Value); err != nil {
			return err
		}
	}
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// --- encoding -------------------------------------------------------------

func httpStatus(code string) int {
	switch code {
	case model.CodeInvalid, model.CodeAuthPending, model.CodeSlowDown, model.CodeExpiredToken, model.CodeAccessDenied:
		return http.StatusBadRequest
	case model.CodeUnknownLabel, model.CodeUnknownAssignee, model.CodeTooBroad:
		return http.StatusUnprocessableEntity
	case model.CodeNotFound:
		return http.StatusNotFound
	case model.CodeConflict, model.CodeCycle, model.CodeLeaseHeld, model.CodeInUse:
		return http.StatusConflict
	case model.CodeForbidden:
		return http.StatusForbidden
	case model.CodeUnauthorized:
		return http.StatusUnauthorized
	case model.CodeUnavailable:
		return http.StatusServiceUnavailable
	case model.CodeCursorReset:
		return http.StatusGone
	case model.CodeTooLarge:
		return http.StatusRequestEntityTooLarge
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
		return model.Invalid("request body larger than %d bytes", maxBodyBytes)
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return model.Invalid("invalid JSON body: %v", err)
	}
	// Decode stops after one value; a second one would otherwise be dropped.
	if len(bytes.TrimSpace(body[dec.InputOffset():])) != 0 {
		return model.Invalid("invalid JSON body: trailing data after the first value")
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

// byID runs a write on the ticket the path's {id} names, resolved inside the
// command so the lookup and the write see the same state.
func byID(r *http.Request, fn func(tx *engine.Tx, n uint32) (any, error)) func(tx *engine.Tx) (any, error) {
	id := r.PathValue("id")
	return func(tx *engine.Tx) (any, error) {
		n, err := tx.Resolve(id)
		if err != nil {
			return nil, err
		}
		return fn(tx, n)
	}
}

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
	writeJSON(w, 200, s.meOf(actor(r), credential(r)))
	return nil
}

// meOf is Me for actor a, authenticated with the raw credential cred,
// with CanMint from the same guard that mints (mintOwnerOf).
func (s *Server) meOf(a model.Actor, cred string) Me {
	m := s.Svc.Me(a)
	if s.Svc.Ctl != nil && (s.InsecureTokenMinting || !strings.HasPrefix(cred, control.TokenPrefix)) {
		_, err := s.mintOwnerOf(cred)
		m.CanMint = err == nil
	}
	m.Local = s.Svc.Ctl == nil // only a local board's daemon runs without one
	return m
}

var (
	errTokenMints = model.Forbidden("tokens can't create or rotate tokens").
			WithHint("run qt admin token add <workspace> <name> on the server, or sign in with SSO and use Settings → Agent tokens, or start qt serve with --insecure-token-minting (CUTIE_INSECURE_TOKEN_MINTING=1)")
	errTokenSessionMints = model.Forbidden("you signed in with a token, which can't create or rotate tokens or approve sign-ins").
				WithHint("run qt admin token add <workspace> <name> on the server, or sign in with SSO instead, or start qt serve with --insecure-token-minting (CUTIE_INSECURE_TOKEN_MINTING=1)")
)

// mintOwner is the one guard on making credentials (T-169): minting and
// rotating tokens, and approving a device sign-in or an MCP client. It
// returns who owns what the request mints. An OIDC session passes, as the
// person. A bearer token, or a browser signed in with one, passes only when
// the server allows insecure minting, owned by that token's owner (its
// principal when it has none). A CI token never passes.
func (s *Server) mintOwner(r *http.Request) (string, error) {
	return s.mintOwnerOf(credential(r))
}

func (s *Server) mintOwnerOf(cred string) (string, error) {
	ctl, err := s.ctl()
	if err != nil {
		return "", err
	}
	owner, method, err := ctl.MintOwner(cred)
	switch {
	case err != nil:
		return "", err
	case method == control.SessionOIDC || s.InsecureTokenMinting:
		return owner, nil
	case method == control.CredentialBearer:
		return "", errTokenMints
	}
	return "", errTokenSessionMints
}

func (s *Server) vocabulary(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Svc.Vocabulary(r.Context(), actor(r))
	if err != nil {
		return err
	}
	writeJSON(w, 200, v)
	return nil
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

func (s *Server) claimIDs(w http.ResponseWriter, r *http.Request) error {
	var in claimIDsReq
	if err := decode(r, &in); err != nil {
		return err
	}
	ttl, err := engine.ParseTTL(in.TTL)
	if err != nil {
		return err
	}
	in.ClaimIDsInput.TTL = ttl
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeWrite, idem(r), func(tx *engine.Tx) (any, error) {
		return tx.ClaimIDs(&in.ClaimIDsInput)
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
	f, err := engine.ParseFields(r.URL.Query().Get("fields"), engine.AllFields|engine.FComments)
	if err != nil {
		return err
	}
	v, err := s.Svc.Get(r.Context(), actor(r), r.PathValue("id"), f)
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
	match := v.Get("match")
	switch match {
	case store.MatchAuto, store.MatchAll, store.MatchAny:
	default:
		return nil, model.Invalid("unknown match %q", match).WithHint("all or any; omit it for every word, then partial matches")
	}
	return &QueryParams{Query: *q, Text: text, Match: match}, nil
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
	var in engine.UpdateInput
	if err := decode(r, &in); err != nil {
		return err
	}
	var err error
	if in.IfVersion, err = ifVersion(r, in.IfVersion); err != nil {
		return err
	}
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeWrite, idem(r), byID(r, func(tx *engine.Tx, n uint32) (any, error) {
		return tx.Update(n, &in)
	}))
	if err != nil {
		return err
	}
	writeResult(w, 200, res)
	return nil
}

func (s *Server) heartbeat(w http.ResponseWriter, r *http.Request) error {
	// A heartbeat takes no body: it renews by the lease's own length. Decoding
	// into an empty struct still rejects a field such as an old client's ttl.
	if err := decode(r, &struct{}{}); err != nil {
		return err
	}
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeWrite, idem(r), byID(r, func(tx *engine.Tx, n uint32) (any, error) {
		return tx.Heartbeat(n)
	}))
	if err != nil {
		return err
	}
	writeResult(w, 200, res)
	return nil
}

func (s *Server) release(w http.ResponseWriter, r *http.Request) error {
	// A release takes no body: an unknown field such as if_version is rejected
	// rather than silently ignored.
	if err := decode(r, &struct{}{}); err != nil {
		return err
	}
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeWrite, idem(r), byID(r, func(tx *engine.Tx, n uint32) (any, error) {
		return tx.Release(n)
	}))
	if err != nil {
		return err
	}
	writeResult(w, 200, res)
	return nil
}

func (s *Server) transition(w http.ResponseWriter, r *http.Request, fn func(tx *engine.Tx, n uint32, v *uint64) (*engine.WriteResult, error)) error {
	var in transitionReq
	if err := decode(r, &in); err != nil {
		return err
	}
	v, err := ifVersion(r, in.IfVersion)
	if err != nil {
		return err
	}
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeWrite, idem(r), byID(r, func(tx *engine.Tx, n uint32) (any, error) {
		return fn(tx, n, v)
	}))
	if err != nil {
		return err
	}
	writeResult(w, 200, res)
	return nil
}

func (s *Server) advance(w http.ResponseWriter, r *http.Request) error {
	var in advanceReq
	if err := decode(r, &in); err != nil {
		return err
	}
	v, err := ifVersion(r, in.IfVersion)
	if err != nil {
		return err
	}
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeWrite, idem(r), byID(r, func(tx *engine.Tx, n uint32) (any, error) {
		return tx.Advance(n, in.To, v, in.Hold)
	}))
	if err != nil {
		return err
	}
	writeResult(w, 200, res)
	return nil
}

func (s *Server) complete(w http.ResponseWriter, r *http.Request) error {
	return s.transition(w, r, (*engine.Tx).Complete)
}

func (s *Server) deleteTicket(w http.ResponseWriter, r *http.Request) error {
	// DELETEs take no body: a guard sent there is an unknown field, not missing.
	if err := decode(r, &struct{}{}); err != nil {
		return err
	}
	var v *uint64
	var err error
	if q := r.URL.Query().Get("if_version"); q != "" {
		x, err := strconv.ParseUint(q, 10, 64)
		if err != nil {
			return model.Invalid("if_version must be a ticket version number")
		}
		v = &x
	} else if v, err = ifVersion(r, nil); err != nil {
		return err
	}
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeAdmin, idem(r), byID(r, func(tx *engine.Tx, n uint32) (any, error) {
		return tx.Delete(n, v)
	}))
	if err != nil {
		return err
	}
	writeResult(w, 200, res)
	return nil
}

func (s *Server) deleteComment(w http.ResponseWriter, r *http.Request) error {
	if err := decode(r, &struct{}{}); err != nil {
		return err
	}
	id, err := strconv.ParseUint(r.PathValue("comment"), 10, 64)
	if err != nil || id == 0 {
		return model.Invalid("comment must be a comment id (a positive number)")
	}
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeWrite, idem(r), byID(r, func(tx *engine.Tx, n uint32) (any, error) {
		return tx.DeleteComment(n, id)
	}))
	if err != nil {
		return err
	}
	writeResult(w, 200, res)
	return nil
}

func (s *Server) listComments(w http.ResponseWriter, r *http.Request) error {
	cs, err := s.Svc.Comments(r.Context(), actor(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, 200, commentsResp{Comments: cs})
	return nil
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) error {
	since, err := parseSince(r.URL.Query().Get("since"))
	if err != nil {
		return err
	}
	var after uint64
	if since != nil {
		after = *since
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	h, err := s.Svc.History(r.Context(), actor(r), r.PathValue("id"), after, limit)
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
	var in commentReq
	if err := decode(r, &in); err != nil {
		return err
	}
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeWrite, idem(r), byID(r, func(tx *engine.Tx, n uint32) (any, error) {
		return tx.Comment(n, in.Body, in.Outcome)
	}))
	if err != nil {
		return err
	}
	writeResult(w, 201, res)
	return nil
}

func (s *Server) batch(w http.ResponseWriter, r *http.Request) error {
	var in batchReq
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
	p, err := s.Svc.Read(r.Context(), actor(r), func(st *engine.State) (any, error) {
		n, err := st.Resolve(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		return st.Plan(n)
	})
	if err != nil {
		return err
	}
	writeJSON(w, 200, p)
	return nil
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
	f, err := s.Svc.WatchFilter(r.Context(), actor(r), q)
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
	f, err := s.Svc.WatchFilter(r.Context(), a, q)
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
		// The stream outlives the middleware's auth check: re-check (cached)
		// so a revoked token or a signed-out session stops receiving events.
		// Headers are already sent, so just end the stream; the client's
		// reconnect gets the 401.
		if _, _, err := s.authenticate(r, true); err != nil {
			return nil
		}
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

func (s *Server) getProjects(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Svc.Read(r.Context(), actor(r), func(st *engine.State) (any, error) {
		return projectsResp{Projects: st.Projects()}, nil
	})
	if err != nil {
		return err
	}
	writeJSON(w, 200, v)
	return nil
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) error {
	var in engine.ProjectInput
	if err := decode(r, &in); err != nil {
		return err
	}
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeAdmin, idem(r), func(tx *engine.Tx) (any, error) {
		return tx.CreateProject(&in)
	})
	if err != nil {
		return err
	}
	writeResult(w, 201, res)
	return nil
}

func (s *Server) updateProject(w http.ResponseWriter, r *http.Request) error {
	var in engine.ProjectPatch
	if err := decode(r, &in); err != nil {
		return err
	}
	prefix := r.PathValue("prefix")
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeAdmin, idem(r), func(tx *engine.Tx) (any, error) {
		return tx.UpdateProject(prefix, &in)
	})
	if err != nil {
		return err
	}
	writeResult(w, 200, res)
	return nil
}

func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request) error {
	if err := decode(r, &struct{}{}); err != nil {
		return err
	}
	prefix := r.PathValue("prefix")
	if _, err := s.Svc.Write(r.Context(), actor(r), model.ScopeAdmin, idem(r), func(tx *engine.Tx) (any, error) {
		return nil, tx.DeleteProject(prefix)
	}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) getStatuses(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Svc.Read(r.Context(), actor(r), func(st *engine.State) (any, error) {
		return statusesResp{Statuses: st.Statuses()}, nil
	})
	if err != nil {
		return err
	}
	writeJSON(w, 200, v)
	return nil
}

func (s *Server) putStatuses(w http.ResponseWriter, r *http.Request) error {
	var in statusesReq
	if err := decode(r, &in); err != nil {
		return err
	}
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeAdmin, idem(r), func(tx *engine.Tx) (any, error) {
		sts, err := tx.SetStatuses(in.Statuses)
		if err != nil {
			return nil, err
		}
		return statusesResp{Statuses: sts}, nil
	})
	if err != nil {
		return err
	}
	writeResult(w, 200, res)
	return nil
}

func (s *Server) getLabels(w http.ResponseWriter, r *http.Request) error {
	q, err := url.ParseQuery(r.URL.RawQuery) // r.URL.Query() drops malformed pairs
	if err != nil {
		return model.Invalid("malformed query: %v", err)
	}
	ls, err := s.Svc.Labels(r.Context(), actor(r), q["in"], q["not_in"])
	if err != nil {
		return err
	}
	writeJSON(w, 200, labelsResp{Labels: ls})
	return nil
}

func (s *Server) postLabels(w http.ResponseWriter, r *http.Request) error {
	var in labelsReq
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
		return labelsCreated{Created: created}, nil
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
	ctl, err := s.ctl()
	if err != nil {
		return err
	}
	a := actor(r)
	all, err := strconv.ParseBool(cmp.Or(r.URL.Query().Get("all"), "false"))
	if err != nil {
		return model.Invalid("all must be true or false")
	}
	var ts []control.TokenInfo
	switch {
	case all && !a.Can(model.ScopeAdmin):
		return model.Forbidden("only an admin sees everyone's tokens").WithHint("leave out all to list yours")
	case all:
		ts, err = ctl.Tokens(a.Workspace)
	default:
		ts, err = ctl.TokensOwnedBy(a.Workspace, a.Name)
	}
	if err != nil {
		return err
	}
	if ts == nil {
		ts = []control.TokenInfo{}
	}
	writeJSON(w, 200, tokensResp{Tokens: ts})
	return nil
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request) error {
	a := actor(r)
	var in tokenReq
	if err := decode(r, &in); err != nil {
		return err
	}
	owner, err := s.mintOwner(r)
	if err != nil {
		return err
	}
	sc, err := model.ParseScope(in.Scope)
	if err != nil {
		return err
	}
	if !a.Can(sc) {
		return model.Forbidden("a %s token cannot mint a %s token", a.Scope, sc).WithHint("mint at most your own scope")
	}
	// A token acts as its owner unless an admin names a service principal.
	principal := cmp.Or(in.Principal, a.Name)
	if principal != a.Name && !a.Can(model.ScopeAdmin) {
		return model.Forbidden("only an admin can mint a token for another principal").WithHint("leave out principal: the token acts as you")
	}
	ctl, err := s.ctl()
	if err != nil {
		return err
	}
	raw, info, err := ctl.MintToken(control.ByCredential(a.Name, credential(r)), a.Workspace, principal, sc, owner, in.Name)
	if err != nil {
		return err
	}
	// A service principal joins once its credential exists (an admin
	// minting for a former member re-adds them, deliberately), so a refused
	// mint adds nobody. Joining after the mint, not before, keeps a revoke
	// of its last other credential racing this mint from sweeping it away
	// with the new token live (RevokeSweep).
	if principal != a.Name {
		if err := s.Svc.join(r.Context(), a, principal, true); err != nil {
			return err
		}
	}
	writeJSON(w, 201, tokenCreated{Token: raw, Info: *info})
	return nil
}

// revokeToken revokes a token, and only that token. A service principal
// left with no credential leaves the workspace (RevokeSweep). Revoking
// needs no SSO sign-in: it is always safe.
func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request) error {
	if err := decode(r, &struct{}{}); err != nil {
		return err
	}
	ctl, err := s.ctl()
	if err != nil {
		return err
	}
	a := actor(r)
	by := control.ByCredential(a.Name, credential(r))
	if err := s.Svc.RevokeSweep(r.Context(), a, func() error {
		if a.Can(model.ScopeAdmin) {
			return ctl.RevokeToken(by, a.Workspace, r.PathValue("id"))
		}
		return ctl.RevokeOwnedToken(by, a.Workspace, r.PathValue("id"), a.Name, a.Scope)
	}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// rotateToken replaces a token's secret (control.RotateToken), past the
// same guard as minting; the new token keeps the old one's owner. It writes
// nothing to the workspace: the principal keeps its membership, assignments
// and leases.
func (s *Server) rotateToken(w http.ResponseWriter, r *http.Request) error {
	if err := decode(r, &struct{}{}); err != nil {
		return err
	}
	ctl, err := s.ctl()
	if err != nil {
		return err
	}
	if _, err := s.mintOwner(r); err != nil {
		return err
	}
	a := actor(r)
	by := control.ByCredential(a.Name, credential(r))
	var raw string
	var info *control.TokenInfo
	if a.Can(model.ScopeAdmin) {
		raw, info, err = ctl.RotateToken(by, a.Workspace, r.PathValue("id"))
	} else {
		raw, info, err = ctl.RotateOwnedToken(by, a.Workspace, r.PathValue("id"), a.Name, a.Scope)
	}
	if err != nil {
		return err
	}
	writeJSON(w, 200, tokenCreated{Token: raw, Info: *info})
	return nil
}

func (s *Server) listIdentities(w http.ResponseWriter, r *http.Request) error {
	ctl, err := s.ctl()
	if err != nil {
		return err
	}
	ids, err := ctl.Identities(actor(r).Workspace)
	if err != nil {
		return err
	}
	if ids == nil {
		ids = []control.Identity{}
	}
	writeJSON(w, 200, identitiesResp{Identities: ids})
	return nil
}

func (s *Server) createIdentity(w http.ResponseWriter, r *http.Request) error {
	var in identityReq
	if err := decode(r, &in); err != nil {
		return err
	}
	sc, err := model.ParseScope(in.Scope)
	if err != nil {
		return err
	}
	ctl, err := s.ctl()
	if err != nil {
		return err
	}
	if err := ctl.CheckInvite(in.Email); err != nil {
		return err
	}
	// Event first: the invitee is a member before their invite exists. A
	// former member's principal is refused (re-add them explicitly first).
	if err := s.Svc.join(r.Context(), actor(r), in.Principal, false); err != nil {
		return err
	}
	id, err := ctl.CreateIdentity(control.ByCredential(actor(r).Name, credential(r)), actor(r).Workspace, in.Email, in.Principal, sc)
	if err != nil {
		return err
	}
	writeJSON(w, 201, id)
	return nil
}

func (s *Server) deleteIdentity(w http.ResponseWriter, r *http.Request) error {
	var in removeReq
	if err := decode(r, &in); err != nil {
		return err
	}
	ctl, err := s.ctl()
	if err != nil {
		return err
	}
	principal, err := ctl.IdentityPrincipal(actor(r).Workspace, r.PathValue("id"))
	if err != nil {
		return err
	}
	if _, err := s.Svc.RemoveMember(r.Context(), actor(r), control.ByCredential(actor(r).Name, credential(r)), principal, in.TransferTo); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) listSessions(w http.ResponseWriter, r *http.Request) error {
	ctl, err := s.ctl()
	if err != nil {
		return err
	}
	ss, err := ctl.Sessions(actor(r).Workspace)
	if err != nil {
		return err
	}
	if ss == nil {
		ss = []control.SessionInfo{}
	}
	if c, err := r.Cookie(SessionCookie); err == nil {
		cur := control.SessionID(c.Value)
		for i := range ss {
			ss[i].Current = ss[i].ID == cur
		}
	}
	writeJSON(w, 200, sessionsResp{Sessions: ss})
	return nil
}

func (s *Server) revokeSession(w http.ResponseWriter, r *http.Request) error {
	if err := decode(r, &struct{}{}); err != nil {
		return err
	}
	ctl, err := s.ctl()
	if err != nil {
		return err
	}
	if err := ctl.RevokeSession(control.ByCredential(actor(r).Name, credential(r)), actor(r).Workspace, r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) listAudit(w http.ResponseWriter, r *http.Request) error {
	ctl, err := s.ctl()
	if err != nil {
		return err
	}
	q := r.URL.Query()
	f := control.AuditFilter{Actor: q.Get("actor"), Actions: list(q["action"])}
	if v := q.Get("since"); v != "" {
		if f.Since, err = time.Parse(time.RFC3339, v); err != nil {
			return model.Invalid("since must be an RFC 3339 time, e.g. 2026-12-01T00:00:00Z")
		}
	}
	if v := q.Get("cursor"); v != "" {
		if f.Before, err = strconv.ParseUint(v, 10, 63); err != nil { // seq is a signed SQLite INTEGER
			return model.Invalid("cursor must be a next_cursor from a previous page")
		}
	}
	if v := q.Get("limit"); v != "" {
		if f.Limit, err = strconv.Atoi(v); err != nil || f.Limit < 1 || f.Limit > 500 {
			return model.Invalid("limit must be 1-500")
		}
	}
	es, next, err := ctl.Audit(actor(r).Workspace, f)
	if err != nil {
		return err
	}
	if es == nil {
		es = []control.AuditEntry{}
	}
	writeJSON(w, 200, auditResp{Entries: es, NextCursor: next})
	return nil
}

func (s *Server) version() string {
	if s.Version == "" {
		return "dev"
	}
	return s.Version
}
