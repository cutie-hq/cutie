package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/model"
)

// OIDCConfig turns on sign-in through an OpenID Connect provider. The
// redirect URL is derived from each request (scheme from TLS or
// X-Forwarded-Proto, host from Host): the provider's registered redirect
// URI is what pins it.
type OIDCConfig struct {
	Issuer, ClientID, ClientSecret string
	// Name labels the sign-in button ("Sign in with <Name>").
	Name string
}

const (
	oidcLoginPath    = "/v1/auth/oidc/login"
	oidcCallbackPath = "/v1/auth/oidc/callback"
	// oidcCookie holds one sign-in's state, nonce, PKCE verifier and
	// return path between login and callback. SameSite=Lax: the return
	// from the provider is a cross-site navigation.
	oidcCookie    = "cutie_oidc"
	oidcCookieTTL = 10 * time.Minute
)

// oidcAuth discovers the provider lazily, on the first sign-in, and again
// after a failure: a provider that is down must not stop qt from starting.
type oidcAuth struct {
	cfg OIDCConfig
	mu  sync.Mutex
	p   *oidc.Provider
}

func (o *oidcAuth) provider(ctx context.Context) (*oidc.Provider, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.p != nil {
		return o.p, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	p, err := oidc.NewProvider(ctx, o.cfg.Issuer)
	if err != nil {
		return nil, err
	}
	o.p = p
	return p, nil
}

func (o *oidcAuth) oauth(p *oidc.Provider, r *http.Request) *oauth2.Config {
	scheme := "http"
	if secure(r) {
		scheme = "https"
	}
	return &oauth2.Config{
		ClientID: o.cfg.ClientID, ClientSecret: o.cfg.ClientSecret,
		Endpoint:    p.Endpoint(),
		RedirectURL: scheme + "://" + r.Host + oidcCallbackPath,
		Scopes:      []string{oidc.ScopeOpenID, "email", "profile"},
	}
}

// oidcState is the cutie_oidc cookie's content.
type oidcState struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Next     string `json:"next"`
}

func randHex() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return fmt.Sprintf("%x", b)
}

// safeNext keeps a return path on this site: an absolute path, never
// protocol-relative, never back to the sign-in page. Query strings stay
// (a device approval page needs its code).
func safeNext(next string) string {
	const home = "/board"
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") {
		return home
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" || u.Path == "/signin" || strings.HasPrefix(u.Path, "//") {
		return home
	}
	return u.RequestURI()
}

func (s *Server) setOIDCCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: oidcCookie, Value: value, Path: "/v1/auth/oidc/", MaxAge: maxAge,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: secure(r),
	})
}

// oidcLogin starts a sign-in: remember state, nonce and the PKCE verifier
// in a short-lived cookie, then send the browser to the provider.
func (s *Server) oidcLogin(w http.ResponseWriter, r *http.Request) {
	if s.oidc == nil {
		writeErr(w, model.NotFound("OIDC sign-in is not configured").WithHint("sign in with an API token"))
		return
	}
	p, err := s.oidc.provider(r.Context())
	if err != nil {
		s.oidcFail(w, r, "failed", "discovery", err)
		return
	}
	st := oidcState{State: randHex(), Nonce: randHex(), Verifier: oauth2.GenerateVerifier(), Next: safeNext(r.URL.Query().Get("next"))}
	b, _ := json.Marshal(st)
	s.setOIDCCookie(w, r, base64.RawURLEncoding.EncodeToString(b), int(oidcCookieTTL/time.Second))
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, s.oidc.oauth(p, r).AuthCodeURL(st.State, oidc.Nonce(st.Nonce), oauth2.S256ChallengeOption(st.Verifier)), http.StatusFound)
}

// flexBool reads a boolean claim that providers send as true or "true";
// anything else, or no claim, is false.
type flexBool bool

func (b *flexBool) UnmarshalJSON(d []byte) error {
	*b = flexBool(string(d) == "true" || string(d) == `"true"`)
	return nil
}

// oidcCallback finishes a sign-in: check state, exchange the code (with
// the PKCE verifier), verify the ID token and its nonce, map the identity,
// and start a session.
func (s *Server) oidcCallback(w http.ResponseWriter, r *http.Request) {
	if s.oidc == nil {
		writeErr(w, model.NotFound("OIDC sign-in is not configured"))
		return
	}
	ctl, err := s.ctl()
	if err != nil {
		writeErr(w, err)
		return
	}
	c, err := r.Cookie(oidcCookie)
	if err != nil {
		s.oidcFail(w, r, "failed", "no sign-in in progress (state cookie missing or expired)", nil)
		return
	}
	s.setOIDCCookie(w, r, "", -1) // one use
	var st oidcState
	b, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil || json.Unmarshal(b, &st) != nil || st.State == "" {
		s.oidcFail(w, r, "failed", "malformed state cookie", err)
		return
	}
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		code := "failed"
		if e == "access_denied" {
			code = "denied"
		}
		s.oidcFail(w, r, code, "provider error: "+e+" "+q.Get("error_description"), nil)
		return
	}
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(st.State)) != 1 {
		s.oidcFail(w, r, "failed", "state mismatch", nil)
		return
	}
	p, err := s.oidc.provider(r.Context())
	if err != nil {
		s.oidcFail(w, r, "failed", "discovery", err)
		return
	}
	tok, err := s.oidc.oauth(p, r).Exchange(r.Context(), q.Get("code"), oauth2.VerifierOption(st.Verifier))
	if err != nil {
		s.oidcFail(w, r, "failed", "code exchange", err)
		return
	}
	rawID, _ := tok.Extra("id_token").(string)
	if rawID == "" {
		s.oidcFail(w, r, "failed", "no id_token in the token response", nil)
		return
	}
	idt, err := p.Verifier(&oidc.Config{ClientID: s.oidc.cfg.ClientID}).Verify(r.Context(), rawID)
	if err != nil {
		s.oidcFail(w, r, "failed", "id_token", err)
		return
	}
	if subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(st.Nonce)) != 1 {
		s.oidcFail(w, r, "failed", "nonce mismatch", nil)
		return
	}
	// The provider vouches for the email with email_verified, or, on
	// Microsoft Entra ID (which never sends email_verified), with xms_edov:
	// the email's domain is verified by the user's home tenant (T-176).
	var claims struct {
		Email    string   `json:"email"`
		Verified flexBool `json:"email_verified"`
		EDOV     flexBool `json:"xms_edov"`
		Name     string   `json:"name"`
	}
	if err := idt.Claims(&claims); err != nil {
		s.oidcFail(w, r, "failed", "id_token claims", err)
		return
	}
	id, err := ctl.ResolveIdentity(idt.Issuer, idt.Subject, claims.Email, claims.Name, bool(claims.Verified) || bool(claims.EDOV))
	if errors.Is(err, control.ErrNotInvited) {
		s.oidcFail(w, r, "not_invited", "not invited: "+claims.Email, nil)
		return
	}
	if err != nil {
		s.oidcFail(w, r, "failed", "identity", err)
		return
	}
	raw, a, err := ctl.SessionFromIdentity(id)
	if err != nil {
		s.oidcFail(w, r, "failed", "session", err)
		return
	}
	if s.Log != nil {
		s.Log.Info("oidc sign-in", "workspace", a.Workspace, "principal", a.Name)
	}
	setSessionCookie(w, r, raw)
	bounce(w, st.Next)
}

// oidcFail logs why a sign-in failed and sends the browser to the sign-in
// page with only a coarse reason: details stay in the server log.
func (s *Server) oidcFail(w http.ResponseWriter, r *http.Request, code, why string, err error) {
	if s.Log != nil {
		s.Log.Warn("oidc sign-in failed", "reason", why, "err", err)
	}
	bounce(w, "/signin?error="+code)
}

// bounce answers with a page on this site that navigates on to path. The
// session cookie is SameSite=Strict, and the browser arrives here at the
// end of a cross-site redirect chain from the provider; a navigation this
// page starts is same-site, so the next page sees the cookie.
func bounce(w http.ResponseWriter, path string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	to := html.EscapeString(path)
	fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><meta http-equiv="refresh" content="0;url=%s"><title>Signing in · cutie</title><p><a href="%s">Continue</a></p>`+"\n", to, to)
}

// authMethods tells the sign-in page what to offer.
func (s *Server) authMethods(w http.ResponseWriter, r *http.Request) error {
	out := AuthMethods{}
	if s.oidc != nil {
		out.OIDC = true
		out.OIDCName = s.oidc.cfg.Name
	}
	writeJSON(w, 200, out)
	return nil
}
