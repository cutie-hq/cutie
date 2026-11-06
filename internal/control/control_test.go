package control

import (
	"path/filepath"
	"testing"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

func open(t *testing.T) *Control {
	t.Helper()
	c, err := Open(filepath.Join(t.TempDir(), "system.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func code(err error) string {
	if me, ok := err.(*model.Error); ok {
		return me.Code
	}
	return ""
}

func TestAuthenticateAndRevoke(t *testing.T) {
	c := open(t)
	w, err := c.CreateWorkspace("acme")
	if err != nil {
		t.Fatal(err)
	}
	raw, info, err := c.CreateToken(w.ID, "agent-1", model.ScopeWrite)
	if err != nil {
		t.Fatal(err)
	}
	a, err := c.Authenticate(raw)
	if err != nil || a.Workspace != w.ID || a.Name != "agent-1" || a.Scope != model.ScopeWrite {
		t.Fatalf("authenticate: %+v %v", a, err)
	}
	if _, err := c.Authenticate(raw + "x"); code(err) != model.CodeUnauthorized {
		t.Fatalf("tampered token: %v", err)
	}
	if _, err := c.Authenticate("nope"); code(err) != model.CodeUnauthorized {
		t.Fatalf("unprefixed token: %v", err)
	}
	// Revocation takes effect immediately on this node (cache is cleared),
	// even though the token was just cached as valid.
	if err := c.RevokeToken(w.ID, info.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Authenticate(raw); code(err) != model.CodeUnauthorized {
		t.Fatalf("revoked token still works: %v", err)
	}
	if err := c.RevokeToken(w.ID, info.ID); code(err) != model.CodeNotFound {
		t.Fatalf("double revoke: %v", err)
	}
}

func TestRevokeTokenRejectsPatterns(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	other, _ := c.CreateWorkspace("other")
	raw1, info1, _ := c.CreateToken(w.ID, "a", model.ScopeAdmin)
	raw2, _, _ := c.CreateToken(w.ID, "b", model.ScopeWrite)
	for _, id := range []string{"%%%%%%%%", "________", "short", info1.ID[:4]} {
		if err := c.RevokeToken(w.ID, id); code(err) != model.CodeInvalid {
			t.Fatalf("id %q: want invalid, got %v", id, err)
		}
	}
	// Another workspace's admin can't revoke this workspace's token.
	if err := c.RevokeToken(other.ID, info1.ID); code(err) != model.CodeNotFound {
		t.Fatalf("cross-workspace revoke: %v", err)
	}
	for _, raw := range []string{raw1, raw2} {
		if _, err := c.Authenticate(raw); err != nil {
			t.Fatalf("token revoked by a rejected request: %v", err)
		}
	}
	if err := c.RevokeToken(w.ID, info1.ID[:8]); err != nil {
		t.Fatalf("8-char prefix: %v", err)
	}
	if _, err := c.Authenticate(raw1); err == nil {
		t.Fatal("prefix revoke did not take effect")
	}
}

func TestCreateTokenValidation(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	if _, _, err := c.CreateToken(w.ID, "Bad Name", model.ScopeRead); code(err) != model.CodeInvalid {
		t.Fatalf("bad principal: %v", err)
	}
	if _, _, err := c.CreateToken("ws_missing", "a", model.ScopeRead); code(err) != model.CodeNotFound {
		t.Fatalf("missing workspace: %v", err)
	}
	if _, err := c.CreateWorkspace("acme"); code(err) != model.CodeInvalid {
		t.Fatalf("duplicate workspace: %v", err)
	}
}
