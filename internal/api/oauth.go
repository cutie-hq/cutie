package api

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/model"
)

// MCP OAuth (T-117): qt is a minimal authorization server, so clients
// that take only a URL (claude.ai connectors) can connect to /mcp: the
// MCP authorization spec's discovery (RFC 9728, RFC 8414), open dynamic
// registration (RFC 7591), and the authorization code grant with PKCE
// S256 only. The authorization endpoint is the web UI's approve page,
// which approves only past mintOwner: signed in through OIDC, or with a
// token when the server allows insecure minting (T-169). Without either it
// is not offered at all (oauthOffered). The token is an ordinary owned
// cutie_ token, so /mcp's bearer check is unchanged. control/oauth.go keeps
// the state.
//
// The metadata, registration and token endpoints speak OAuth (form bodies,
// {error, error_description}, unknown registration fields ignored), so
// they sit outside the route table, like the OIDC redirects.

const (
	prmPath           = "/.well-known/oauth-protected-resource"
	asMetaPath        = "/.well-known/oauth-authorization-server"
	oauthPage         = "/oauth/authorize"
	oauthTokenPath    = "/v1/oauth/token"
	oauthRegisterPath = "/v1/oauth/register"
	// oauthBodyMax bounds registration and token request bodies.
	oauthBodyMax = 16 << 10
	// Registration limits.
	maxRedirectURIs   = 5
	maxRedirectURI    = 512
	maxClientName     = 40
	defaultClientName = "MCP client"
)

// mcpResource is /mcp's resource identifier as the client reaches it.
func mcpResource(r *http.Request) string { return origin(r) + "/mcp" }

// prmURL is where /mcp's protected resource metadata is.
func prmURL(r *http.Request) string { return origin(r) + prmPath + "/mcp" }

// oauthOffered reports whether this server offers MCP OAuth: a control DB,
// and someone able to approve (an OIDC sign-in, or insecure token minting).
// A local board's socket never does.
func (s *Server) oauthOffered() bool {
	return s.Svc.Ctl != nil && (s.oidc != nil || s.InsecureTokenMinting)
}

var errNoOAuth = model.NotFound("connecting an app is not configured on this server: it needs OIDC sign-in").
	WithHint("give the app a token from qt admin token add instead")

// mountOAuth adds the protocol endpoints, when oauthOffered (/mcp
// mounted).
func (s *Server) mountOAuth(mux *http.ServeMux) {
	prm := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
			Resource:               mcpResource(r),
			AuthorizationServers:   []string{origin(r)},
			BearerMethodsSupported: []string{"header"},
		}).ServeHTTP(w, r)
	})
	for path, h := range map[string]http.HandlerFunc{
		prmPath:           prm,
		prmPath + "/mcp":  prm,
		asMetaPath:        s.oauthMeta,
		oauthRegisterPath: s.oauthRegister,
		oauthTokenPath:    s.oauthToken,
	} {
		mux.Handle(path, s.instrument(path, h))
	}
}

// authServerMeta is RFC 8414 metadata. The SDK type has no RFC 9207 iss
// flag, and writes jwks_uri even when empty: the outer field (shallower,
// so it wins) leaves it out.
type authServerMeta struct {
	oauthex.AuthServerMeta
	JWKSURI      string `json:"jwks_uri,omitempty"`
	ISSParameter bool   `json:"authorization_response_iss_parameter_supported"`
}

// oauthCORS lets browser-based clients reach the protocol endpoints: they
// carry no cookies, so any origin is safe. It answers a preflight itself.
func oauthCORS(w http.ResponseWriter, r *http.Request, method string) bool {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Allow-Methods", method+", OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return true
	}
	if r.Method != method {
		h.Set("Allow", method+", OPTIONS")
		oauthError(w, http.StatusMethodNotAllowed, "invalid_request", "use "+method)
		return true
	}
	return false
}

// oauthError answers in OAuth's error shape (RFC 6749 §5.2, RFC 7591 §3.2.2).
func oauthError(w http.ResponseWriter, status int, code, desc string) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, oauthex.ClientRegistrationError{ErrorCode: code, ErrorDescription: desc})
}

func (s *Server) oauthMeta(w http.ResponseWriter, r *http.Request) {
	if oauthCORS(w, r, http.MethodGet) {
		return
	}
	o := origin(r)
	writeJSON(w, 200, authServerMeta{AuthServerMeta: oauthex.AuthServerMeta{
		Issuer:                            o,
		AuthorizationEndpoint:             o + oauthPage,
		TokenEndpoint:                     o + oauthTokenPath,
		RegistrationEndpoint:              o + oauthRegisterPath,
		ScopesSupported:                   []string{"read", "write", "admin"},
		ResponseTypesSupported:            []string{"code"},
		GrantTypesSupported:               []string{"authorization_code"},
		TokenEndpointAuthMethodsSupported: []string{"none"},
		CodeChallengeMethodsSupported:     []string{"S256"},
	}, ISSParameter: true})
}

// loopback: a host only this computer answers on (RFC 8252 §7.3).
func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// checkRedirectURI accepts https, or http to a loopback host (the MCP
// spec's rule), absolute, with no fragment or user info, and its host in
// ASCII: the approve page shows that host as where the access goes, and a
// Unicode look-alike (claude.аi with a Cyrillic а) would pass for another.
func checkRedirectURI(s string) error {
	if len(s) > maxRedirectURI {
		return errors.New("redirect URI longer than 512 bytes")
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.Fragment != "" || strings.Contains(s, "#") || u.User != nil {
		return errors.New("redirect URI " + s + " must be an absolute URL with no fragment or user info")
	}
	for _, b := range []byte(u.Hostname()) {
		if b >= utf8.RuneSelf {
			return errors.New("redirect URI " + s + " must name its host in ASCII (an internationalized domain in its xn-- form)")
		}
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback(u.Hostname())) {
		return errors.New("redirect URI " + s + " must use https, or http to localhost")
	}
	return nil
}

// redirectMatches: got is one of the client's redirect URIs, exactly, or
// for a loopback one with any port (RFC 8252 §7.3; Claude Code picks a
// free port per sign-in).
func redirectMatches(registered []string, got string) bool {
	for _, r := range registered {
		if r == got {
			return true
		}
	}
	g, err := url.Parse(got)
	if err != nil || g.Scheme != "http" || !loopback(g.Hostname()) || g.User != nil || g.Fragment != "" {
		return false
	}
	for _, r := range registered {
		u, err := url.Parse(r)
		if err == nil && u.Scheme == "http" && u.Hostname() == g.Hostname() && u.EscapedPath() == g.EscapedPath() && u.RawQuery == g.RawQuery {
			return true
		}
	}
	return false
}

// clientName is a registered name made safe to show: trimmed, at most
// maxClientName bytes, and display text (model.CheckDisplayName), else
// defaultClientName. It is the client's own claim, unverified.
func clientName(s string) string {
	n := strings.TrimSpace(s)
	if len(n) > maxClientName {
		i := maxClientName
		for i > 0 && !utf8.RuneStart(n[i]) {
			i--
		}
		n = strings.TrimSpace(n[:i])
	}
	if model.CheckDisplayName("client name", n) != nil {
		return defaultClientName
	}
	return n
}

// oauthRegister is open dynamic client registration (RFC 7591): it grants
// nothing, since every token needs a signed-in person's approval. Clients
// are public, so the reply replaces whatever auth method and grant types
// were asked for with the only ones qt has.
func (s *Server) oauthRegister(w http.ResponseWriter, r *http.Request) {
	if oauthCORS(w, r, http.MethodPost) {
		return
	}
	var in oauthex.ClientRegistrationMetadata
	// Unknown metadata is ignored (RFC 7591 §2), unlike the API's strict input.
	if err := json.NewDecoder(io.LimitReader(r.Body, oauthBodyMax)).Decode(&in); err != nil {
		oauthError(w, 400, "invalid_client_metadata", "the body must be a JSON object of client metadata: "+err.Error())
		return
	}
	if len(in.RedirectURIs) == 0 || len(in.RedirectURIs) > maxRedirectURIs {
		oauthError(w, 400, "invalid_redirect_uri", "register 1 to 5 redirect_uris")
		return
	}
	for _, u := range in.RedirectURIs {
		if err := checkRedirectURI(u); err != nil {
			oauthError(w, 400, "invalid_redirect_uri", err.Error())
			return
		}
	}
	ctl, err := s.ctl()
	if err != nil {
		writeErr(w, err)
		return
	}
	cl, err := ctl.RegisterOAuthClient(clientName(in.ClientName), in.RedirectURIs)
	if err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, &oauthex.ClientRegistrationResponse{
		ClientRegistrationMetadata: oauthex.ClientRegistrationMetadata{
			RedirectURIs:            cl.RedirectURIs,
			ClientName:              cl.Name,
			TokenEndpointAuthMethod: "none",
			GrantTypes:              []string{"authorization_code"},
			ResponseTypes:           []string{"code"},
		},
		ClientID:         cl.ID,
		ClientIDIssuedAt: cl.CreatedAt,
	})
}

// resourceOK: a resource indicator (RFC 8707) names /mcp on this server,
// scheme and host compared case-insensitively, a trailing slash ignored.
func resourceOK(r *http.Request, res string) bool {
	norm := func(s string) string {
		u, err := url.Parse(strings.TrimSuffix(s, "/"))
		if err != nil || u.Fragment != "" || u.RawQuery != "" {
			return "\x00"
		}
		return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host) + u.EscapedPath()
	}
	return norm(res) == norm(mcpResource(r))
}

// single is the only value of a parameter: OAuth parameters must not
// repeat (RFC 6749 §3.1).
func single(q url.Values, k string) (string, bool) {
	v := q[k]
	if len(v) > 1 {
		return "", false
	}
	if len(v) == 0 {
		return "", true
	}
	return v[0], true
}

// authzReq is a checked authorization request.
type authzReq struct {
	client             *control.OAuthClient
	redirect, state    string
	challenge, iss     string
	access             model.Scope // the default access, before the person's cap
	redirectHost, name string
}

// back is the client's redirect URI with params added, for the browser
// to follow: the code, or an error (RFC 6749 §4.1.2), plus state and iss
// (RFC 9207).
func (q *authzReq) back(params url.Values) string {
	u, _ := url.Parse(q.redirect)
	v := u.Query()
	for k, vs := range params {
		v[k] = vs
	}
	if q.state != "" {
		v.Set("state", q.state)
	}
	v.Set("iss", q.iss)
	u.RawQuery = v.Encode()
	return u.String()
}

// fail is an error the client should hear about: extra.redirect is the way
// back to it, which the page offers and never follows by itself (anyone
// can register a redirect URI, so that would be an open redirect).
func (q *authzReq) fail(code, desc string) error {
	return model.Invalid("%s", desc).With("redirect", q.back(url.Values{"error": {code}, "error_description": {desc}}))
}

// authorizeQuery documents the authorization request's parameters.
type authorizeQuery struct {
	ResponseType        string `query:"response_type" jsonschema:"code"`
	ClientID            string `query:"client_id"`
	RedirectURI         string `query:"redirect_uri" jsonschema:"one the client registered (any port for a loopback one)"`
	State               string `query:"state"`
	CodeChallenge       string `query:"code_challenge" jsonschema:"PKCE: base64url(sha256(code_verifier))"`
	CodeChallengeMethod string `query:"code_challenge_method" jsonschema:"S256"`
	Scope               string `query:"scope" jsonschema:"space-separated; only sets the default access (read if read alone is asked for, else write)"`
	Resource            string `query:"resource" jsonschema:"RFC 8707: this server's /mcp URL"`
}

// parseAuthorize checks an authorization request (its query string). A
// bad client or redirect URI is shown to the person, never redirected
// to; other errors carry the redirect that tells the client.
func (s *Server) parseAuthorize(r *http.Request, raw string) (*authzReq, error) {
	ctl, err := s.ctl()
	if err != nil {
		return nil, err
	}
	q, err := url.ParseQuery(raw)
	if err != nil {
		return nil, model.Invalid("malformed authorization request: %v", err)
	}
	id, ok1 := single(q, "client_id")
	redirect, ok2 := single(q, "redirect_uri")
	if !ok1 || !ok2 || id == "" || redirect == "" {
		return nil, model.Invalid("the authorization request needs one client_id and one redirect_uri").WithHint("start again from the app you are connecting")
	}
	cl, err := ctl.OAuthClientByID(id)
	if err != nil {
		return nil, model.Invalid("this app's registration is unknown here (client %q)", id).WithHint("connect again from the app; if it brings you back here, remove this server from the app (or clear its saved sign-in) and add it again, so it registers anew")
	}
	if !redirectMatches(cl.RedirectURIs, redirect) {
		return nil, model.Invalid("redirect_uri %q is not one %s registered", redirect, cl.Name).WithHint("start again from the app you are connecting")
	}
	u, _ := url.Parse(redirect)
	ar := &authzReq{client: cl, redirect: redirect, iss: origin(r), redirectHost: u.Hostname()}
	state, ok := single(q, "state")
	if !ok {
		return nil, model.Invalid("state is repeated").WithHint("start again from the app you are connecting")
	}
	ar.state = state
	for _, k := range []string{"response_type", "code_challenge", "code_challenge_method", "scope", "resource"} {
		if _, ok := single(q, k); !ok {
			return nil, ar.fail("invalid_request", k+" is repeated")
		}
	}
	if rt := q.Get("response_type"); rt != "code" {
		return nil, ar.fail("unsupported_response_type", "only response_type=code is supported")
	}
	ar.challenge = q.Get("code_challenge")
	if q.Get("code_challenge_method") != "S256" || len(ar.challenge) != 43 || !base64url(ar.challenge) {
		return nil, ar.fail("invalid_request", "PKCE is required: code_challenge (S256, base64url) and code_challenge_method=S256")
	}
	if res := q.Get("resource"); res != "" && !resourceOK(r, res) {
		return nil, ar.fail("invalid_target", "resource must be this server's MCP endpoint, "+mcpResource(r))
	}
	// The scope only sets the default: read when read is all the app asked
	// for among qt's scopes (others, e.g. offline_access, are ignored).
	var asked []string
	for _, s := range strings.Fields(q.Get("scope")) {
		if s == "read" || s == "write" || s == "admin" {
			asked = append(asked, s)
		}
	}
	ar.access = model.ScopeWrite
	if len(asked) > 0 && !slices.ContainsFunc(asked, func(s string) bool { return s != "read" }) {
		ar.access = model.ScopeRead
	}
	ar.name = cl.Name + " (" + ar.redirectHost + ")"
	for len(ar.name) > control.MaxTokenName {
		_, n := utf8.DecodeLastRuneInString(ar.name)
		ar.name = ar.name[:len(ar.name)-n]
	}
	return ar, nil
}

// base64url: only the URL-safe base64 alphabet, no padding (RFC 7636 §4.2).
func base64url(s string) bool {
	_, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil
}

// OAuthRequest describes an authorization request for the approve page.
type OAuthRequest struct {
	Client       string `json:"client" jsonschema:"the app's name, as it registered itself (unverified)"`
	RedirectHost string `json:"redirect_host" jsonschema:"where approving sends the access: the host the app registered"`
	Local        bool   `json:"local,omitempty" jsonschema:"the redirect is to a program on this computer (a loopback address)"`
	Access       string `json:"access" enum:"read,write,admin" jsonschema:"the default access: write, or read if the app asked only for read; at most yours"`
}

// OAuthDecision approves or denies an authorization request.
type OAuthDecision struct {
	Request string `json:"request" jsonschema:"the authorization request's query string, as the approve page received it"`
	Approve bool   `json:"approve,omitempty"`
	Access  string `json:"access,omitempty" enum:"read,write,admin" jsonschema:"the token's scope, at most your own; default the request's access"`
}

// OAuthRedirect is where the browser goes next: back to the app with a
// code, or with access_denied.
type OAuthRedirect struct {
	Redirect string `json:"redirect"`
}

func (s *Server) getAuthorize(w http.ResponseWriter, r *http.Request) error {
	if !s.oauthOffered() {
		return errNoOAuth
	}
	ar, err := s.parseAuthorize(r, r.URL.RawQuery)
	if err != nil {
		return err
	}
	writeJSON(w, 200, OAuthRequest{
		Client: ar.client.Name, RedirectHost: ar.redirectHost, Local: loopback(ar.redirectHost),
		Access: min(ar.access, actor(r).Scope).String(),
	})
	return nil
}

var errOAuthNeedsBrowser = model.Forbidden("connections are approved in the browser, signed in").WithHint("open the link the app showed you")

func (s *Server) decideAuthorize(w http.ResponseWriter, r *http.Request) error {
	if !s.oauthOffered() {
		return errNoOAuth
	}
	if !viaCookie(r) {
		return errOAuthNeedsBrowser
	}
	var in OAuthDecision
	if err := decode(r, &in); err != nil {
		return err
	}
	ar, err := s.parseAuthorize(r, in.Request)
	if err != nil {
		return err
	}
	if !in.Approve {
		writeJSON(w, 200, OAuthRedirect{Redirect: ar.back(url.Values{"error": {"access_denied"}, "error_description": {"the person denied access"}})})
		return nil
	}
	// The exchange mints for whoever approved: the same guard as minting.
	if _, err := s.mintOwner(r); err != nil {
		return err
	}
	a := actor(r)
	sc := min(ar.access, a.Scope)
	if in.Access != "" {
		if sc, err = model.ParseScope(in.Access); err != nil {
			return err
		}
		if !a.Can(sc) {
			return model.Forbidden("you are %s: an app can't get %s", a.Scope, sc).WithHint("choose at most your own scope")
		}
	}
	ctl, err := s.ctl()
	if err != nil {
		return err
	}
	code, err := ctl.IssueOAuthCode(control.ByCredential(a.Name, credential(r)), a.Workspace, control.OAuthGrant{
		ClientID: ar.client.ID, RedirectURI: ar.redirect, Challenge: ar.challenge, Scope: sc, Name: ar.name,
	}, credential(r))
	if err != nil {
		return err
	}
	writeJSON(w, 200, OAuthRedirect{Redirect: ar.back(url.Values{"code": {code}})})
	return nil
}

// oauthTokenResp is RFC 6749 §5.1's answer. No refresh token and no
// expires_in: the token lasts until revoked or 90 days unused, and the
// client authorizes again after a 401.
type oauthTokenResp struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	Scope       string `json:"scope"`
}

// oauthToken exchanges an authorization code (RFC 6749 §4.1.3 with PKCE).
func (s *Server) oauthToken(w http.ResponseWriter, r *http.Request) {
	if oauthCORS(w, r, http.MethodPost) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, oauthBodyMax)
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/x-www-form-urlencoded" {
		oauthError(w, 400, "invalid_request", "the body must be application/x-www-form-urlencoded")
		return
	}
	if err := r.ParseForm(); err != nil {
		oauthError(w, 400, "invalid_request", "the body must be application/x-www-form-urlencoded")
		return
	}
	f := r.PostForm
	for _, k := range []string{"grant_type", "code", "redirect_uri", "client_id", "code_verifier", "resource"} {
		if _, ok := single(f, k); !ok {
			oauthError(w, 400, "invalid_request", k+" is repeated")
			return
		}
	}
	if f.Get("grant_type") != "authorization_code" {
		oauthError(w, 400, "unsupported_grant_type", "only authorization_code is supported")
		return
	}
	// A public client names itself in the body; tolerate HTTP Basic too.
	id := f.Get("client_id")
	if u, _, ok := r.BasicAuth(); ok {
		if bu, err := url.QueryUnescape(u); err == nil && (id == "" || id == bu) {
			id = bu
		} else {
			oauthError(w, 400, "invalid_request", "client_id differs between the body and Authorization")
			return
		}
	}
	code, redirect, verifier := f.Get("code"), f.Get("redirect_uri"), f.Get("code_verifier")
	if id == "" || code == "" || redirect == "" || verifier == "" {
		oauthError(w, 400, "invalid_request", "client_id, code, redirect_uri and code_verifier are required")
		return
	}
	if res := f.Get("resource"); res != "" && !resourceOK(r, res) {
		oauthError(w, 400, "invalid_target", "resource must be this server's MCP endpoint, "+mcpResource(r))
		return
	}
	ctl, err := s.ctl()
	if err != nil {
		writeErr(w, err)
		return
	}
	if _, err := ctl.OAuthClientByID(id); err != nil {
		oauthError(w, 401, control.OAuthInvalidClient, "unknown client")
		return
	}
	raw, ti, err := ctl.ExchangeOAuthCode(code, id, redirect, verifier)
	var me *model.Error
	if errors.As(err, &me) && me.Code == control.OAuthInvalidGrant {
		oauthError(w, 400, me.Code, me.Message)
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	if s.Log != nil {
		s.Log.Info("oauth token issued", "principal", ti.Principal, "name", ti.Name, "scope", ti.Scope)
	}
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Pragma", "no-cache")
	writeJSON(w, 200, oauthTokenResp{AccessToken: raw, TokenType: "Bearer", Scope: ti.Scope})
}

// challenge is /mcp's 401 header: where to find how to get a token
// (RFC 9728 §5.1), and invalid_token when one was sent (RFC 6750 §3).
func challenge(r *http.Request) string {
	c := `Bearer resource_metadata="` + prmURL(r) + `"`
	if r.Header.Get("Authorization") != "" {
		c += `, error="invalid_token"`
	}
	return c
}
