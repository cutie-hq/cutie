package control

import (
	"fmt"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/cutie-hq/cutie/internal/model"
)

const testRedirect = "https://app.example/callback"

// oauthCode registers a client, approves it as the browser session sess
// and returns the client, the code and its PKCE verifier.
func oauthCode(t *testing.T, c *Control, sess string, scope model.Scope) (*OAuthClient, string, string) {
	t.Helper()
	cl, err := c.RegisterOAuthClient("App", []string{testRedirect})
	if err != nil {
		t.Fatal(err)
	}
	a, err := c.AuthenticateSession(sess)
	if err != nil {
		t.Fatal(err)
	}
	v := oauth2.GenerateVerifier()
	code, err := c.IssueOAuthCode(ByCredential(a.Name, sess), a.Workspace, OAuthGrant{ClientID: cl.ID, RedirectURI: testRedirect, Challenge: oauth2.S256ChallengeFromVerifier(v), Scope: scope, Name: "App (app.example)"}, sess)
	if err != nil {
		t.Fatal(err)
	}
	return cl, code, v
}

func TestOAuthCodeExchange(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	ann, annInfo, _ := c.CreateToken(w.ID, "ann", model.ScopeWrite)
	sess, _, err := c.SessionFromToken(ann)
	if err != nil {
		t.Fatal(err)
	}

	// The token is owned by and acts as the approver, idle-lapsing.
	cl, code, v := oauthCode(t, c, sess, model.ScopeAdmin)
	raw, ti, err := c.ExchangeOAuthCode(code, cl.ID, testRedirect, v)
	if err != nil {
		t.Fatal(err)
	}
	if ti.Owner != "ann" || ti.Principal != "ann" || ti.Scope != "write" || ti.Name != "App (app.example)" || ti.ExpiresAt == nil {
		t.Fatalf("token (scope capped at the approver's): %+v", ti)
	}
	if a, err := c.Authenticate(raw); err != nil || a.Name != "ann" {
		t.Fatalf("authenticate: %+v %v", a, err)
	}

	// Approving again mints a second token and leaves the first live.
	cl2, code2, v2 := oauthCode(t, c, sess, model.ScopeRead)
	raw2, _, err := c.ExchangeOAuthCode(code2, cl2.ID, testRedirect, v2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Authenticate(raw); err != nil {
		t.Fatalf("first token after a second approval: %v", err)
	}

	// A replayed code is refused and revokes the token it gave.
	if _, _, err := c.ExchangeOAuthCode(code2, cl2.ID, testRedirect, v2); code0(err) != OAuthInvalidGrant {
		t.Fatalf("replay: %v", err)
	}
	if _, err := c.Authenticate(raw2); code0(err) != model.CodeUnauthorized {
		t.Fatalf("token of a replayed code still works: %v", err)
	}

	// Revoking the sign-in token leaves what it approved: tokens have no
	// lineage (T-169).
	if err := c.RevokeToken(ServerAdmin, w.ID, annInfo.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Authenticate(raw); err != nil {
		t.Fatalf("token went with its approver's sign-in token: %v", err)
	}
}

// code0 is code(), for tests whose authorization-code variable shadows it.
func code0(err error) string { return code(err) }

func TestOAuthCodeChecks(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	ann, _, _ := c.CreateToken(w.ID, "ann", model.ScopeWrite)
	sess, _, _ := c.SessionFromToken(ann)
	other, _ := c.RegisterOAuthClient("Other", []string{testRedirect})

	// Any mismatch is invalid_grant and burns the code.
	for name, try := range map[string]func(cl *OAuthClient, code, v string) error{
		"wrong verifier": func(cl *OAuthClient, code, v string) error {
			_, _, err := c.ExchangeOAuthCode(code, cl.ID, testRedirect, v+"x")
			return err
		},
		"another client": func(cl *OAuthClient, code, v string) error {
			_, _, err := c.ExchangeOAuthCode(code, other.ID, testRedirect, v)
			return err
		},
		"another redirect": func(cl *OAuthClient, code, v string) error {
			_, _, err := c.ExchangeOAuthCode(code, cl.ID, testRedirect+"2", v)
			return err
		},
	} {
		cl, code, v := oauthCode(t, c, sess, model.ScopeWrite)
		if err := try(cl, code, v); code0(err) != OAuthInvalidGrant {
			t.Fatalf("%s: %v", name, err)
		}
		if _, _, err := c.ExchangeOAuthCode(code, cl.ID, testRedirect, v); code0(err) != OAuthInvalidGrant {
			t.Fatalf("%s: the code survived: %v", name, err)
		}
	}

	// Expired.
	cl, code, v := oauthCode(t, c, sess, model.ScopeWrite)
	if _, err := c.db.Exec(`UPDATE oauth_codes SET expires_at = ?`, time.Now().Add(-time.Second).UnixNano()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.ExchangeOAuthCode(code, cl.ID, testRedirect, v); code0(err) != OAuthInvalidGrant {
		t.Fatalf("expired: %v", err)
	}

	// The approving browser signed out before the exchange: nothing.
	cl, code, v = oauthCode(t, c, sess, model.ScopeWrite)
	if err := c.DeleteSession(sess); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.ExchangeOAuthCode(code, cl.ID, testRedirect, v); code0(err) != OAuthInvalidGrant {
		t.Fatalf("ended session: %v", err)
	}
	if _, _, err := c.ExchangeOAuthCode("co_nope", cl.ID, testRedirect, v); code0(err) != OAuthInvalidGrant {
		t.Fatalf("unknown code: %v", err)
	}
}

func TestOAuthTokenIdleAndClientPruning(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	ann, _, _ := c.CreateToken(w.ID, "ann", model.ScopeWrite)
	sess, _, _ := c.SessionFromToken(ann)
	cl, code, v := oauthCode(t, c, sess, model.ScopeWrite)
	raw, _, err := c.ExchangeOAuthCode(code, cl.ID, testRedirect, v)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.Exec(`UPDATE tokens SET last_used_at = ? WHERE kind = 'oauth'`, time.Now().Add(-DeviceIdleTTL-time.Hour).UnixNano()); err != nil {
		t.Fatal(err)
	}
	c.clearCache()
	if _, err := c.Authenticate(raw); code0(err) != model.CodeUnauthorized {
		t.Fatalf("idle OAuth token still works: %v", err)
	}

	// A registration never approved within DeviceIdleTTL is dropped at the
	// next one. A younger one stays (the client may still come back with
	// it), and an approved one always does, however long ago.
	long := time.Now().Add(-DeviceIdleTTL - time.Hour).UnixNano()
	stale, _ := c.RegisterOAuthClient("Stale", []string{testRedirect})
	young, _ := c.RegisterOAuthClient("Young", []string{testRedirect})
	if _, err := c.db.Exec(`UPDATE oauth_clients SET created_at = ? WHERE id = ?`, time.Now().Add(-25*time.Hour).UnixNano(), young.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.Exec(`UPDATE oauth_clients SET created_at = ?, used_at = ? WHERE id = ?`, long, long, cl.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.Exec(`UPDATE oauth_clients SET created_at = ? WHERE id = ?`, long, stale.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RegisterOAuthClient("New", []string{testRedirect}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.OAuthClientByID(stale.ID); code0(err) != model.CodeNotFound {
		t.Fatalf("stale client kept: %v", err)
	}
	if _, err := c.OAuthClientByID(young.ID); err != nil {
		t.Fatalf("a day-old registration dropped: %v", err)
	}
	if got, err := c.OAuthClientByID(cl.ID); err != nil || got.Name != "App" || got.RedirectURIs[0] != testRedirect {
		t.Fatalf("client approved long ago: %+v %v", got, err)
	}
}

// A flood of registrations keeps the newest MaxUnapprovedOAuthClients
// unapproved ones; approved clients are untouched and a fresh client still
// signs in (T-208).
func TestOAuthUnapprovedClientCap(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	ann, _, _ := c.CreateToken(w.ID, "ann", model.ScopeWrite)
	sess, _, _ := c.SessionFromToken(ann)
	approved, _, _ := oauthCode(t, c, sess, model.ScopeWrite)
	// Approved long ago, before every flood row.
	if _, err := c.db.Exec(`UPDATE oauth_clients SET created_at = 1 WHERE id = ?`, approved.ID); err != nil {
		t.Fatal(err)
	}
	base := time.Now().Add(-time.Hour).UnixNano()
	seedRows(t, c, MaxUnapprovedOAuthClients-1, `INSERT INTO oauth_clients(id, name, redirect_uris, created_at) VALUES (?, 'Flood', '[]', ?)`,
		func(i int) []any { return []any{fmt.Sprintf("flood%05d", i), base + int64(i)} })
	const unapproved = `SELECT count(*) FROM oauth_clients WHERE used_at IS NULL`
	for range 3 {
		if _, err := c.RegisterOAuthClient("Flood", []string{testRedirect}); err != nil {
			t.Fatal(err)
		}
	}
	if n := tableRows(t, c, unapproved); n != MaxUnapprovedOAuthClients {
		t.Fatalf("%d unapproved clients, want %d", n, MaxUnapprovedOAuthClients)
	}
	// Three registrations past the cap's last free row dropped the two
	// oldest unapproved ones.
	for i, want := range map[int]bool{0: false, 1: false, 2: true, MaxUnapprovedOAuthClients - 2: true} {
		_, err := c.OAuthClientByID(fmt.Sprintf("flood%05d", i))
		if got := err == nil; got != want {
			t.Fatalf("flood%05d kept = %v, want %v (%v)", i, got, want, err)
		}
	}
	if got, err := c.OAuthClientByID(approved.ID); err != nil || got.Name != "App" {
		t.Fatalf("approved client: %+v %v", got, err)
	}
	cl, code, v := oauthCode(t, c, sess, model.ScopeWrite)
	raw, _, err := c.ExchangeOAuthCode(code, cl.ID, testRedirect, v)
	if err != nil {
		t.Fatalf("a fresh client after the flood: %v", err)
	}
	if _, err := c.Authenticate(raw); err != nil {
		t.Fatal(err)
	}
	if n := tableRows(t, c, unapproved); n != MaxUnapprovedOAuthClients-1 {
		t.Fatalf("%d unapproved clients after a fresh one was approved, want %d", n, MaxUnapprovedOAuthClients-1)
	}
}
