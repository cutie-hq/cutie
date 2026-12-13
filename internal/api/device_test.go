package api_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/model"
)

// withOIDC serves e with OIDC sign-in configured. The provider is never
// contacted: discovery is lazy, and the device flow doesn't use it.
func (e *env) withOIDC() *env {
	e.srv.Close()
	e.srv = httptest.NewServer((&api.Server{Svc: e.svc, OIDC: &api.OIDCConfig{Issuer: "http://127.0.0.1:1", ClientID: "qt", ClientSecret: "s"}}).Handler())
	return e
}

var sameSite = []string{"Sec-Fetch-Site", "same-origin"}

// startDevice starts a device sign-in for device and returns the device
// and user codes.
func (e *env) startDevice(t *testing.T, device string) (string, string) {
	t.Helper()
	r := e.do("", "POST", "/v1/auth/device", map[string]any{"device": device})
	if r.code != 200 {
		t.Fatalf("start: %d %s", r.code, r.raw)
	}
	return r.body["device_code"].(string), r.body["user_code"].(string)
}

// TestDeviceSignInAddress: the approve page's address is the connection's,
// whatever X-Forwarded-For says, unless the server is told a proxy sets
// that header (--trusted-proxy); then it is the nearest proxy's view
// (T-213).
func TestDeviceSignInAddress(t *testing.T) {
	e := newEnv(t).withOIDC()
	sess := e.sso("agent-1", model.ScopeWrite)
	ip := func(xff ...string) any { // one X-Forwarded-For line each
		t.Helper()
		var hdr []string
		for _, line := range xff {
			hdr = append(hdr, "X-Forwarded-For", line)
		}
		r := e.do("", "POST", "/v1/auth/device", map[string]any{"device": "ann@laptop"}, hdr...)
		if r.code != 200 {
			t.Fatalf("start: %d %s", r.code, r.raw)
		}
		d := e.cookieDo(sess, "GET", "/v1/auth/device/"+r.body["user_code"].(string), nil)
		if d.code != 200 {
			t.Fatalf("details: %d %s", d.code, d.raw)
		}
		return d.body["ip"]
	}
	if got := ip("9.9.9.9"); got != "127.0.0.1" {
		t.Fatalf("spoofed X-Forwarded-For shown without --trusted-proxy: %v", got)
	}

	e.srv.Close()
	e.srv = httptest.NewServer((&api.Server{Svc: e.svc, TrustedProxy: true,
		OIDC: &api.OIDCConfig{Issuer: "http://127.0.0.1:1", ClientID: "qt", ClientSecret: "s"}}).Handler())
	if got := ip("203.0.113.9, 198.51.100.7"); got != "198.51.100.7" {
		t.Fatalf("behind a trusted proxy: %v, want the last hop", got)
	}
	// A proxy that adds its own line (HAProxy's option forwardfor) leaves
	// the client's first: the last line's last hop is the proxy's view.
	if got := ip("9.9.9.9", "203.0.113.9, 198.51.100.7"); got != "198.51.100.7" {
		t.Fatalf("behind a trusted proxy, two lines: %v, want the last line's last hop", got)
	}
	if got := ip(); got != "127.0.0.1" {
		t.Fatalf("trusted proxy, no header: %v", got)
	}
}

func (e *env) pollDevice(code string) resp {
	return e.do("", "POST", "/v1/auth/device/token", map[string]any{"device_code": code})
}

func TestDeviceSignInNeedsOIDC(t *testing.T) {
	e := newEnv(t)
	r := e.do("", "POST", "/v1/auth/device", map[string]any{"device": "ann@laptop"})
	if r.code != 404 || r.errCode() != "not_found" || !strings.Contains(r.raw, "OIDC") {
		t.Fatalf("unconfigured: %d %s", r.code, r.raw)
	}
}

func TestDeviceSignIn(t *testing.T) {
	e := newEnv(t).withOIDC()
	r := e.do("", "POST", "/v1/auth/device", map[string]any{"device": "ann@laptop"})
	if r.code != 200 || r.body["interval"] != 5.0 || r.body["expires_in"] != 600.0 {
		t.Fatalf("start: %d %s", r.code, r.raw)
	}
	dev, user := r.body["device_code"].(string), r.body["user_code"].(string)
	if r.body["verification_uri"] != e.srv.URL+"/device" || r.body["verification_uri_complete"] != e.srv.URL+"/device?code="+user {
		t.Fatalf("verification URIs: %s", r.raw)
	}
	// Another sign-in: pending until approved, and polling at once again
	// is too fast.
	other, _ := e.startDevice(t, "ann@desktop")
	if p := e.pollDevice(other); p.code != 400 || p.errCode() != "authorization_pending" {
		t.Fatalf("pending: %d %s", p.code, p.raw)
	}
	if p := e.pollDevice(other); p.errCode() != "slow_down" || !strings.Contains(p.raw, `"interval":10`) {
		t.Fatalf("re-poll at once: %d %s", p.code, p.raw)
	}

	// The approve page's details (the address: TestDeviceSignInAddress).
	sess := e.sso("agent-1", model.ScopeWrite)
	d := e.cookieDo(sess, "GET", "/v1/auth/device/"+strings.ToLower(user), nil)
	if d.code != 200 || d.body["device"] != "ann@laptop" || d.body["client"] != "qt-cli" || d.body["user_code"] != user {
		t.Fatalf("details: %d %s", d.code, d.raw)
	}

	// Approving takes the browser session, from this site.
	if a := e.do(e.agent, "POST", "/v1/auth/device/"+user+"/approve", map[string]any{}); a.code != 403 {
		t.Fatalf("bearer approve: %d %s", a.code, a.raw)
	}
	if a := e.cookieDo(sess, "POST", "/v1/auth/device/"+user+"/approve", map[string]any{}, "Sec-Fetch-Site", "cross-site"); a.code != 403 {
		t.Fatalf("cross-site approve: %d %s", a.code, a.raw)
	}
	if a := e.cookieDo(sess, "POST", "/v1/auth/device/"+user+"/approve", map[string]any{"scope": "admin"}, sameSite...); a.code != 403 {
		t.Fatalf("write session asking for admin: %d %s", a.code, a.raw)
	}
	if a := e.cookieDo(sess, "POST", "/v1/auth/device/"+user+"/approve", map[string]any{}, sameSite...); a.code != 204 {
		t.Fatalf("approve: %d %s", a.code, a.raw)
	}
	if a := e.cookieDo(sess, "POST", "/v1/auth/device/"+user+"/approve", map[string]any{}, sameSite...); a.code != 404 {
		t.Fatalf("approve twice: %d %s", a.code, a.raw)
	}

	// Approved: the poll mints a token as the approver, once.
	p := e.pollDevice(dev)
	tok, _ := p.body["token"].(string)
	info, _ := p.body["info"].(map[string]any)
	if p.code != 200 || !strings.HasPrefix(tok, "cutie_") || info["name"] != "ann@laptop qt-cli" || info["owner"] != "agent-1" || info["scope"] != "write" || info["expires_at"] == nil {
		t.Fatalf("token: %d %s", p.code, p.raw)
	}
	if me := e.do(tok, "GET", "/v1/me", nil); me.code != 200 || me.body["principal"] != "agent-1" || me.body["scope"] != "write" {
		t.Fatalf("device token: %d %s", me.code, me.raw)
	}
	if p := e.pollDevice(dev); p.errCode() != "expired_token" {
		t.Fatalf("poll after redeeming: %d %s", p.code, p.raw)
	}
	if l := e.do(e.agent, "GET", "/v1/tokens", nil); !strings.Contains(l.raw, `"name":"ann@laptop qt-cli"`) {
		t.Fatalf("listed: %s", l.raw)
	}

	// Signing in again from the laptop replaces its token.
	dev2, user2 := e.startDevice(t, "ann@laptop")
	if a := e.cookieDo(sess, "POST", "/v1/auth/device/"+user2+"/approve", map[string]any{"scope": "read"}, sameSite...); a.code != 204 {
		t.Fatalf("approve read: %d %s", a.code, a.raw)
	}
	p = e.pollDevice(dev2)
	tok2, _ := p.body["token"].(string)
	if p.code != 200 || p.body["info"].(map[string]any)["scope"] != "read" {
		t.Fatalf("second token: %d %s", p.code, p.raw)
	}
	if me := e.do(tok, "GET", "/v1/me", nil); me.code != 401 {
		t.Fatalf("replaced token still works: %d", me.code)
	}
	// Revoking the token signs the device out.
	id := p.body["info"].(map[string]any)["id"].(string)
	if r := e.do(e.agent, "DELETE", "/v1/tokens/"+id, nil); r.code != 204 {
		t.Fatalf("revoke: %d %s", r.code, r.raw)
	}
	if me := e.do(tok2, "GET", "/v1/me", nil); me.code != 401 {
		t.Fatalf("revoked device token still works: %d", me.code)
	}
}

func TestDeviceSignInDenyAndScopes(t *testing.T) {
	e := newEnv(t).withOIDC()
	dev, user := e.startDevice(t, "ann@laptop")
	sess := e.sso("viewer", model.ScopeRead)
	if r := e.do(e.read, "POST", "/v1/auth/device/"+user+"/deny", nil); r.code != 403 {
		t.Fatalf("bearer deny: %d %s", r.code, r.raw)
	}
	if r := e.cookieDo(sess, "POST", "/v1/auth/device/"+user+"/deny", nil, sameSite...); r.code != 204 {
		t.Fatalf("deny: %d %s", r.code, r.raw)
	}
	if p := e.pollDevice(dev); p.errCode() != "access_denied" {
		t.Fatalf("denied: %d %s", p.code, p.raw)
	}
	if r := e.cookieDo(sess, "GET", "/v1/auth/device/"+user, nil); r.code != 404 {
		t.Fatalf("denied code still shown: %d", r.code)
	}

	// A read session's default is read; an admin may choose admin.
	dev, user = e.startDevice(t, "ann@desktop")
	if r := e.cookieDo(sess, "POST", "/v1/auth/device/"+user+"/approve", nil, sameSite...); r.code != 204 {
		t.Fatalf("read approve: %d %s", r.code, r.raw)
	}
	if p := e.pollDevice(dev); p.body["info"].(map[string]any)["scope"] != "read" {
		t.Fatalf("read default: %s", p.raw)
	}
	dev, user = e.startDevice(t, "root@server")
	admin := e.sso("root", model.ScopeAdmin)
	if r := e.cookieDo(admin, "POST", "/v1/auth/device/"+user+"/approve", map[string]any{"scope": "admin"}, sameSite...); r.code != 204 {
		t.Fatalf("admin approve: %d %s", r.code, r.raw)
	}
	if p := e.pollDevice(dev); p.body["info"].(map[string]any)["scope"] != "admin" {
		t.Fatalf("admin opt-in: %s", p.raw)
	}

	// The approving browser signing out before the poll approves nothing.
	dev, user = e.startDevice(t, "ann@tablet")
	if r := e.cookieDo(admin, "POST", "/v1/auth/device/"+user+"/approve", nil, sameSite...); r.code != 204 {
		t.Fatalf("approve: %d %s", r.code, r.raw)
	}
	if r := e.cookieDo(admin, "DELETE", "/v1/session", nil, sameSite...); r.code != 204 {
		t.Fatalf("sign out: %d %s", r.code, r.raw)
	}
	if p := e.pollDevice(dev); p.errCode() != "access_denied" {
		t.Fatalf("approval by a signed-out session: %d %s", p.code, p.raw)
	}
	if r := e.do("", "POST", "/v1/auth/device", map[string]any{"device": ""}); r.code != 400 {
		t.Fatalf("empty device: %d %s", r.code, r.raw)
	}
}
