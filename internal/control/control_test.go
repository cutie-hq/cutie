package control

import (
	"database/sql"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
	"github.com/cutie-hq/cutie/internal/sqlmigrate"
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
	if err := c.RevokeToken(ServerAdmin, w.ID, info.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Authenticate(raw); code(err) != model.CodeUnauthorized {
		t.Fatalf("revoked token still works: %v", err)
	}
	if err := c.RevokeToken(ServerAdmin, w.ID, info.ID); code(err) != model.CodeNotFound {
		t.Fatalf("double revoke: %v", err)
	}
}

// The auth cache is bounded without ever flushing valid entries wholesale,
// a revocation during a lookup wins over the lookup's answer, and no
// unauthenticated request flushes it (T-209).
func TestAuthCacheBounds(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	raw, _, err := c.CreateToken(w.ID, "agent-1", model.ScopeWrite)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("spray of bogus tokens keeps valid entries", func(t *testing.T) {
		if _, err := c.Authenticate(raw); err != nil {
			t.Fatal(err)
		}
		c.mu.Lock()
		for i := len(c.neg); i < authCacheMax; i++ {
			c.neg[fmt.Sprint("bogus-", i)] = time.Now()
		}
		c.mu.Unlock()
		if _, err := c.Authenticate(TokenPrefix + "bogus"); code(err) != model.CodeUnauthorized {
			t.Fatalf("bogus token: %v", err)
		}
		if n := len(c.neg); n != 1 {
			t.Fatalf("a full refused map is dropped whole: %d entries", n)
		}
		// Revoke behind the cache's back: only the cached entry still admits it.
		if _, err := c.db.Exec(`UPDATE tokens SET revoked_at = 1`); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Authenticate(raw); err != nil {
			t.Fatalf("valid entry evicted by refusals: %v", err)
		}
		if _, err := c.db.Exec(`UPDATE tokens SET revoked_at = NULL`); err != nil {
			t.Fatal(err)
		}
		c.clearCache()
	})

	t.Run("full valid map evicts one entry", func(t *testing.T) {
		c.mu.Lock()
		for i := 0; i < authCacheMax; i++ {
			c.cache[fmt.Sprint("valid-", i)] = cached{at: time.Now()}
		}
		c.mu.Unlock()
		if _, err := c.Authenticate(raw); err != nil {
			t.Fatal(err)
		}
		if _, there := c.cache[hashToken(raw)]; !there || len(c.cache) != authCacheMax {
			t.Fatalf("cached %v, %d entries; want it cached among %d", there, len(c.cache), authCacheMax)
		}
		c.clearCache()
	})

	t.Run("revocation during the lookup is not re-cached", func(t *testing.T) {
		unauth := model.Errf(model.CodeUnauthorized, "no")
		calls := 0
		lookup := func(string) (model.Actor, time.Time, error) {
			calls++
			if calls == 1 {
				c.clearCache() // a revocation commits while this lookup runs
			}
			return model.Actor{Name: "agent-1"}, time.Time{}, nil
		}
		if a, err := c.cachedAuth("h", unauth, lookup); err != nil || a.Name != "agent-1" {
			t.Fatalf("in-flight answer: %+v %v", a, err)
		}
		if _, there := c.cache["h"]; there {
			t.Fatal("a lookup that spanned a revocation was cached")
		}
		c.cachedAuth("h", unauth, lookup)
		c.cachedAuth("h", unauth, lookup)
		if calls != 2 {
			t.Fatalf("lookups = %d, want 2 (the second answer is cached)", calls)
		}
	})

	t.Run("signing out an unknown session keeps valid entries", func(t *testing.T) {
		if _, err := c.Authenticate(raw); err != nil {
			t.Fatal(err)
		}
		// DELETE /v1/session needs no credential: any cs_ cookie reaches this.
		if err := c.DeleteSession(SessionPrefix + "unknown"); err != nil {
			t.Fatal(err)
		}
		if _, there := c.cache[hashToken(raw)]; !there {
			t.Fatal("signing out an unknown session flushed the auth cache")
		}
	})
}

// A token under the old qt_ prefix is refused even when its hash is stored
// and live: only cutie_ tokens authenticate (T-97, no fallback).
func TestOldPrefixTokenRejected(t *testing.T) {
	c := open(t)
	w, err := c.CreateWorkspace("acme")
	if err != nil {
		t.Fatal(err)
	}
	raw, _, err := c.CreateToken(w.ID, "agent-1", model.ScopeWrite)
	if err != nil {
		t.Fatal(err)
	}
	old := "qt_" + strings.TrimPrefix(raw, TokenPrefix)
	if _, err := c.db.Exec(`UPDATE tokens SET hash = ? WHERE hash = ?`, hashToken(old), hashToken(raw)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Authenticate(old); code(err) != model.CodeUnauthorized {
		t.Fatalf("qt_ token: %v", err)
	}
}

func TestRevokeTokenRejectsPatterns(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	other, _ := c.CreateWorkspace("other")
	raw1, info1, _ := c.CreateToken(w.ID, "a", model.ScopeAdmin)
	raw2, _, _ := c.CreateToken(w.ID, "b", model.ScopeWrite)
	for _, id := range []string{"%%%%%%%%", "________", "short", info1.ID[:4]} {
		if err := c.RevokeToken(ServerAdmin, w.ID, id); code(err) != model.CodeInvalid {
			t.Fatalf("id %q: want invalid, got %v", id, err)
		}
	}
	// Another workspace's admin can't revoke this workspace's token.
	if err := c.RevokeToken(ServerAdmin, other.ID, info1.ID); code(err) != model.CodeNotFound {
		t.Fatalf("cross-workspace revoke: %v", err)
	}
	for _, raw := range []string{raw1, raw2} {
		if _, err := c.Authenticate(raw); err != nil {
			t.Fatalf("token revoked by a rejected request: %v", err)
		}
	}
	if err := c.RevokeToken(ServerAdmin, w.ID, info1.ID[:8]); err != nil {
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
	// "me" and "-" mean the caller and nobody wherever a person is named;
	// "system" is the server's own actor.
	for _, p := range []string{"me", "-", "system"} {
		if err := ValidPrincipal(p); code(err) != model.CodeInvalid || err.(*model.Error).Hint == "" {
			t.Fatalf("ValidPrincipal(%q) = %v, want invalid with a hint", p, err)
		}
		if _, _, err := c.CreateToken(w.ID, p, model.ScopeRead); code(err) != model.CodeInvalid {
			t.Fatalf("reserved principal %q: %v", p, err)
		}
		if _, err := c.CreateIdentity(ServerAdmin, w.ID, "x@example.com", p, model.ScopeRead); code(err) != model.CodeInvalid {
			t.Fatalf("reserved identity principal %q: %v", p, err)
		}
	}
	if _, _, err := c.CreateToken("ws_missing", "a", model.ScopeRead); code(err) != model.CodeNotFound {
		t.Fatalf("missing workspace: %v", err)
	}
	if _, err := c.CreateWorkspace("acme"); code(err) != model.CodeInvalid {
		t.Fatalf("duplicate workspace: %v", err)
	}
}

func TestOldSchemaGainsTokenColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "system.db")
	db, err := sql.Open("sqlite3", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	// The tokens table as it was before owner and name.
	for _, q := range []string{
		`CREATE TABLE workspaces (id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, created_at INTEGER NOT NULL)`,
		`CREATE TABLE tokens (hash TEXT PRIMARY KEY, workspace_id TEXT NOT NULL REFERENCES workspaces(id), principal TEXT NOT NULL, scope INTEGER NOT NULL, created_at INTEGER NOT NULL, revoked_at INTEGER)`,
		`INSERT INTO workspaces VALUES ('ws_old', 'old', 1)`,
		`INSERT INTO tokens VALUES ('` + hashToken("cutie_old") + `', 'ws_old', 'legacy', 3, 1, NULL)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	for range 2 { // reopening is a no-op
		c, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if a, err := c.Authenticate("cutie_old"); err != nil || a.Name != "legacy" {
			t.Fatalf("old token: %+v %v", a, err)
		}
		ts, err := c.Tokens("ws_old")
		if err != nil || len(ts) != 1 || ts[0].Owner != "" {
			t.Fatalf("tokens: %+v %v", ts, err)
		}
		// Baselined as version 1, then migrated to the latest.
		if v, _ := sqlmigrate.Version(c.db); v != latest(t) {
			t.Fatalf("user_version %d, want %d", v, latest(t))
		}
		c.Close()
	}
	if err := CheckSchema(path); err != nil {
		t.Fatalf("check after baseline: %v", err)
	}
}

func latest(t *testing.T) int {
	n, err := sqlmigrate.Latest(migrationFS())
	if err != nil || n < 1 {
		t.Fatalf("latest migration: %d %v", n, err)
	}
	return n
}

// A new system.db ends at the latest migration, and admin tools' check
// accepts it.
func TestFreshSchemaIsLatest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "system.db")
	c, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if v, _ := sqlmigrate.Version(c.db); v != latest(t) {
		t.Fatalf("user_version %d, want %d", v, latest(t))
	}
	if err := CheckSchema(path); err != nil {
		t.Fatal(err)
	}
}

// A system.db from before T-169 records which token minted which
// (tokens.parent). Migration 0004 drops that: a child stays live when its
// parent is revoked, as the upgrade note in design.md §12 says.
func TestUpgradeDropsTokenLineage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "system.db")
	v3 := fstest.MapFS{}
	for _, name := range []string{"0001_init.sql", "0002_identity_name.sql", "0003_ci_trust.sql"} {
		body, err := fs.ReadFile(migrationFS(), name)
		if err != nil {
			t.Fatal(err)
		}
		v3[name] = &fstest.MapFile{Data: body}
	}
	db, err := sql.Open("sqlite3", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqlmigrate.Up(db, v3, path); err != nil {
		t.Fatal(err)
	}
	parent, child := TokenPrefix+"parent", TokenPrefix+"child"
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO workspaces(id, name, created_at) VALUES ('w1', 'acme', 1)`, nil},
		{`INSERT INTO tokens(hash, workspace_id, principal, scope, created_at, owner) VALUES (?, 'w1', 'ann', ?, 1, 'ann')`, []any{hashToken(parent), model.ScopeWrite}},
		{`INSERT INTO tokens(hash, workspace_id, principal, scope, created_at, owner, parent) VALUES (?, 'w1', 'ann', ?, 1, 'ann', ?)`, []any{hashToken(child), model.ScopeRead, hashToken(parent)}},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	c, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var cols int
	if err := c.db.QueryRow(`SELECT count(*) FROM pragma_table_info('tokens') WHERE name = 'parent'`).Scan(&cols); err != nil || cols != 0 {
		t.Fatalf("tokens.parent still there: %d %v", cols, err)
	}
	if err := c.RevokeToken(ServerAdmin, "w1", hashToken(parent)[:12]); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Authenticate(parent); code(err) != model.CodeUnauthorized {
		t.Fatalf("revoked parent: %v", err)
	}
	if a, err := c.Authenticate(child); err != nil || a.Name != "ann" {
		t.Fatalf("child of a revoked token after the upgrade: %+v %v", a, err)
	}
}

// A system.db a newer qt wrote is refused by Open and by the admin check;
// an older one passes Open (which migrates it) but not the admin check.
func TestSchemaVersionGuard(t *testing.T) {
	path := filepath.Join(t.TempDir(), "system.db")
	c, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	setVersion := func(v int) {
		if _, err := c.db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, v)); err != nil {
			t.Fatal(err)
		}
	}
	setVersion(latest(t) + 1)
	c.Close()
	if _, err := Open(path); err == nil || !strings.Contains(err.Error(), "upgrade qt") {
		t.Fatalf("Open: want an upgrade error, got %v", err)
	}
	if err := CheckSchema(path); err == nil || !strings.Contains(err.Error(), "open it with the server first") {
		t.Fatalf("CheckSchema newer: %v", err)
	}
	older := filepath.Join(t.TempDir(), "system.db")
	if c, err = Open(older); err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	setVersion(latest(t) - 1)
	if err := CheckSchema(older); err == nil {
		t.Fatal("CheckSchema accepted an older schema")
	}
}

func TestOwnedTokens(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	mine, info, err := c.MintToken(ServerAdmin, w.ID, "ann", model.ScopeWrite, "ann", "laptop")
	if err != nil || info.Owner != "ann" || info.Name != "laptop" {
		t.Fatalf("mint: %+v %v", info, err)
	}
	_, bobs, _ := c.MintToken(ServerAdmin, w.ID, "bob", model.ScopeWrite, "bob", "")
	_, server, _ := c.CreateToken(w.ID, "ann", model.ScopeAdmin) // ownerless, same principal

	if ts, _ := c.TokensOwnedBy(w.ID, "ann"); len(ts) != 1 || ts[0].ID != info.ID {
		t.Fatalf("ann's tokens: %+v", ts)
	}
	if ts, _ := c.Tokens(w.ID); len(ts) != 3 {
		t.Fatalf("all tokens: %+v", ts)
	}
	// Someone else's token, or an ownerless one, is not found to an owner.
	for _, id := range []string{bobs.ID, server.ID} {
		if err := c.RevokeOwnedToken(ServerAdmin, w.ID, id, "ann", model.ScopeAdmin); code(err) != model.CodeNotFound {
			t.Fatalf("revoke %s as ann: %v", id, err)
		}
	}
	if err := c.RevokeOwnedToken(ServerAdmin, w.ID, server.ID, "", model.ScopeAdmin); code(err) != model.CodeNotFound {
		t.Fatalf("revoke with no owner: %v", err)
	}
	// Another of ann's tokens (as insecure minting would make with mine)
	// records nothing about mine: revoking mine leaves it live (T-169).
	other, _, err := c.MintToken(ServerAdmin, w.ID, "ann", model.ScopeRead, "ann", "")
	if err != nil {
		t.Fatal(err)
	}
	// No stronger than the caller: a read credential can't revoke a write token.
	if err := c.RevokeOwnedToken(ServerAdmin, w.ID, info.ID, "ann", model.ScopeRead); code(err) != model.CodeNotFound {
		t.Fatalf("revoke a write token at read: %v", err)
	}
	if err := c.RevokeOwnedToken(ServerAdmin, w.ID, info.ID, "ann", model.ScopeWrite); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Authenticate(mine); code(err) != model.CodeUnauthorized {
		t.Fatalf("revoked: %v", err)
	}
	if _, err := c.Authenticate(other); err != nil {
		t.Fatalf("revoking one token took another: %v", err)
	}
	if ts, _ := c.Tokens(w.ID); len(ts) != 4 {
		t.Fatalf("revoked tokens stay listed: %+v", ts)
	}
	if _, _, err := c.MintToken(ServerAdmin, w.ID, "ann", model.ScopeRead, "ann", strings.Repeat("x", MaxTokenName+1)); code(err) != model.CodeInvalid {
		t.Fatalf("long name: %v", err)
	}
	if _, _, err := c.MintToken(ServerAdmin, w.ID, "ann", model.ScopeRead, "ann", "fizz\x1b[2J"); code(err) != model.CodeInvalid {
		t.Fatalf("control character in name: %v", err)
	}
	// Display text (model.CheckDisplayName): an emoji's zero-width joiner is fine.
	if _, ti, err := c.MintToken(ServerAdmin, w.ID, "ann", model.ScopeRead, "ann", "👩\u200d💻"); err != nil || ti.Name != "👩\u200d💻" {
		t.Fatalf("emoji name: %+v %v", ti, err)
	}
}

func TestIdentityBindAndRemove(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	ann, err := c.CreateIdentity(ServerAdmin, w.ID, " Ann@Example.COM ", "ann", model.ScopeWrite)
	if err != nil || ann.Email != "ann@example.com" {
		t.Fatalf("invite: %+v %v", ann, err)
	}
	if _, err := c.CreateIdentity(ServerAdmin, w.ID, "ann@example.com", "ann2", model.ScopeRead); code(err) != model.CodeInvalid {
		t.Fatalf("duplicate email: %v", err)
	}
	if _, err := c.CreateIdentity(ServerAdmin, w.ID, "other@example.com", "ann", model.ScopeRead); code(err) != model.CodeInvalid {
		t.Fatalf("duplicate principal: %v", err)
	}
	if _, err := c.CreateIdentity(ServerAdmin, w.ID, "not-an-email", "x", model.ScopeRead); code(err) != model.CodeInvalid {
		t.Fatalf("bad email: %v", err)
	}

	const iss = "https://idp.example"
	if _, err := c.ResolveIdentity(iss, "sub-1", "ann@example.com", "", false); err != ErrNotInvited {
		t.Fatalf("unverified email: %v", err)
	}
	if _, err := c.ResolveIdentity(iss, "sub-1", "nobody@example.com", "", true); err != ErrNotInvited {
		t.Fatalf("uninvited: %v", err)
	}
	id, err := c.ResolveIdentity(iss, "sub-1", "ANN@example.com", "", true)
	if err != nil || id != ann.ID {
		t.Fatalf("bind: %q %v", id, err)
	}
	// Bound: the subject alone matches (the email changed at the provider) ...
	if id, err := c.ResolveIdentity(iss, "sub-1", "ann@new.example", "", true); err != nil || id != ann.ID {
		t.Fatalf("rebind by subject: %q %v", id, err)
	}
	// ... and another subject with the invited email is refused.
	if _, err := c.ResolveIdentity(iss, "sub-2", "ann@example.com", "", true); err != ErrNotInvited {
		t.Fatalf("second subject: %v", err)
	}
	if ids, _ := c.Identities(w.ID); len(ids) != 1 || ids[0].BoundAt == nil {
		t.Fatalf("identities: %+v", ids)
	}

	sess, a, err := c.SessionFromIdentity(id)
	if err != nil || a.Name != "ann" || a.Scope != model.ScopeWrite {
		t.Fatalf("session: %+v %v", a, err)
	}
	owned, _, _ := c.MintToken(ServerAdmin, w.ID, "ann", model.ScopeWrite, "ann", "agent")
	ownedSess, _, err := c.SessionFromToken(owned)
	if err != nil {
		t.Fatal(err)
	}
	bobs, _, _ := c.MintToken(ServerAdmin, w.ID, "bob", model.ScopeWrite, "bob", "")
	server, _, _ := c.CreateToken(w.ID, "ann", model.ScopeWrite)
	for _, raw := range []string{sess, ownedSess} {
		if _, err := c.AuthenticateSession(raw); err != nil {
			t.Fatal(err) // cached as valid before the removal
		}
	}
	if changed, err := c.RemoveMember(ServerAdmin, w.ID, "ann"); err != nil || !changed {
		t.Fatal(changed, err)
	}
	for _, raw := range []string{sess, ownedSess} {
		if _, err := c.AuthenticateSession(raw); code(err) != model.CodeUnauthorized {
			t.Fatalf("session after removal: %v", err)
		}
	}
	if _, err := c.Authenticate(owned); code(err) != model.CodeUnauthorized {
		t.Fatalf("owned token after removal: %v", err)
	}
	// A token acting as ann is hers whoever minted it (T-129).
	if _, err := c.Authenticate(server); code(err) != model.CodeUnauthorized {
		t.Fatalf("ownerless token with her principal after removal: %v", err)
	}
	if _, err := c.Authenticate(bobs); err != nil {
		t.Fatalf("unrelated token revoked: %v", err)
	}
	if _, err := c.IdentityPrincipal(w.ID, id); code(err) != model.CodeNotFound {
		t.Fatalf("identity after removal: %v", err)
	}
	if changed, err := c.RemoveMember(ServerAdmin, w.ID, "ann"); err != nil || changed {
		t.Fatalf("second removal: changed=%v %v", changed, err)
	}
}

// A first sign-in binds its invite while other sign-ins write sessions.
// Each Begin must take the write lock up front: a deferred transaction that
// read before another connection committed fails its write at once with
// "database is locked", whatever the busy timeout (the CI failure on T-114).
func TestBindUnderConcurrentWrites(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	tok, _, _ := c.CreateToken(w.ID, "bot", model.ScopeWrite)
	const rounds, binds = 10, 4
	for r := 0; r < rounds; r++ {
		start := make(chan struct{})
		errs := make(chan error, 2*binds)
		var wg sync.WaitGroup
		for i := 0; i < binds; i++ {
			email := fmt.Sprintf("p%d-%d@example.com", r, i)
			if _, err := c.CreateIdentity(ServerAdmin, w.ID, email, fmt.Sprintf("p%d-%d", r, i), model.ScopeWrite); err != nil {
				t.Fatal(err)
			}
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				_, err := c.ResolveIdentity("https://idp.example", "sub-"+email, email, "", true)
				errs <- err
			}()
			go func() {
				defer wg.Done()
				<-start
				_, _, err := c.SessionFromToken(tok)
				errs <- err
			}()
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("round %d: %v", r, err)
			}
		}
	}
}

func TestSessions(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	tok, info, _ := c.CreateToken(w.ID, "ann", model.ScopeAdmin)
	raw, a, err := c.SessionFromToken(tok)
	if err != nil || a.Name != "ann" || !strings.HasPrefix(raw, SessionPrefix) || strings.Contains(raw, tok) {
		t.Fatalf("session: %q %+v %v", raw, a, err)
	}
	if got, err := c.AuthenticateSession(raw); err != nil || got != a {
		t.Fatalf("authenticate: %+v %v", got, err)
	}
	// A token is not a session id, and a session id is not a token.
	if _, err := c.AuthenticateSession(tok); code(err) != model.CodeUnauthorized {
		t.Fatalf("token as session: %v", err)
	}
	if _, err := c.Authenticate(raw); code(err) != model.CodeUnauthorized {
		t.Fatalf("session as token: %v", err)
	}
	ss, _ := c.Sessions(w.ID)
	if len(ss) != 1 || ss[0].ID != SessionID(raw) || ss[0].Method != SessionToken {
		t.Fatalf("sessions: %+v", ss)
	}

	// Revoking the token ends its sessions, and they leave the list.
	if err := c.RevokeToken(ServerAdmin, w.ID, info.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AuthenticateSession(raw); code(err) != model.CodeUnauthorized {
		t.Fatalf("after token revoke: %v", err)
	}
	if ss, _ := c.Sessions(w.ID); len(ss) != 0 {
		t.Fatalf("a dead session is listed: %+v", ss)
	}

	tok2, _, _ := c.CreateToken(w.ID, "bob", model.ScopeRead)
	s2, _, _ := c.SessionFromToken(tok2)
	s3, _, _ := c.SessionFromToken(tok2)
	c.AuthenticateSession(s2)
	if err := c.RevokeSession(ServerAdmin, w.ID, SessionID(s2)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AuthenticateSession(s2); code(err) != model.CodeUnauthorized {
		t.Fatalf("revoked session: %v", err)
	}
	if err := c.RevokeSession(ServerAdmin, w.ID, "zz"); code(err) != model.CodeInvalid {
		t.Fatalf("bad id: %v", err)
	}
	other, _ := c.CreateWorkspace("other")
	if err := c.RevokeSession(ServerAdmin, other.ID, SessionID(s3)); code(err) != model.CodeNotFound {
		t.Fatalf("cross-workspace revoke: %v", err)
	}
	if err := c.DeleteSession(s3); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AuthenticateSession(s3); code(err) != model.CodeUnauthorized {
		t.Fatalf("signed out: %v", err)
	}

	// Expired sessions are refused (and pruned on the next sign-in).
	s4, _, _ := c.SessionFromToken(tok2)
	if _, err := c.db.Exec(`UPDATE sessions SET expires_at = 1`); err != nil {
		t.Fatal(err)
	}
	c.clearCache()
	if _, err := c.AuthenticateSession(s4); code(err) != model.CodeUnauthorized {
		t.Fatalf("expired: %v", err)
	}
	c.SessionFromToken(tok2)
	var n int
	c.db.QueryRow(`SELECT count(*) FROM sessions`).Scan(&n)
	if n != 1 {
		t.Fatalf("expired sessions not pruned: %d rows", n)
	}
}

// The membership sync and the last-admin guard read principals from
// invites and unrevoked tokens.
func TestCredentialedAndAdminPrincipals(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	other, _ := c.CreateWorkspace("other")
	if _, err := c.CreateIdentity(ServerAdmin, w.ID, "ann@example.com", "ann", model.ScopeAdmin); err != nil {
		t.Fatal(err)
	}
	c.CreateToken(w.ID, "root", model.ScopeAdmin)
	c.CreateToken(w.ID, "ci-bot", model.ScopeWrite)
	_, gone, _ := c.CreateToken(w.ID, "old", model.ScopeAdmin)
	c.CreateToken(other.ID, "elsewhere", model.ScopeAdmin)
	if err := c.RevokeToken(ServerAdmin, w.ID, gone.ID); err != nil {
		t.Fatal(err)
	}
	got, err := c.CredentialedPrincipals(w.ID)
	if err != nil || strings.Join(got, " ") != "ann ci-bot root" {
		t.Fatalf("credentialed = %v %v", got, err)
	}
	got, err = c.AdminPrincipals(w.ID, "")
	if err != nil || strings.Join(got, " ") != "ann root" {
		t.Fatalf("admins = %v %v", got, err)
	}
	// An admin token root minted for ops-bot goes when root is removed.
	c.MintToken(ServerAdmin, w.ID, "ops-bot", model.ScopeAdmin, "root", "")
	got, _ = c.AdminPrincipals(w.ID, "root")
	if strings.Join(got, " ") != "ann" {
		t.Fatalf("admins left after removing root = %v", got)
	}
}

// A system.db at T-124's baseline (version 1) is refused by the admin
// check until the server opens it, which migrates it to identities.name.
func TestVersion1GainsIdentityName(t *testing.T) {
	path := filepath.Join(t.TempDir(), "system.db")
	db, err := sql.Open("sqlite3", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	body, err := fs.ReadFile(migrationFS(), "0001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		string(body),
		`INSERT INTO workspaces(id, name, created_at) VALUES ('ws_v1', 'v1', 1)`,
		`INSERT INTO identities(id, workspace_id, email, principal, scope, created_at) VALUES ('idn_v1', 'ws_v1', 'ann@example.com', 'ann', 2, 1)`,
		`PRAGMA user_version = 1`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	if err := CheckSchema(path); err == nil {
		t.Fatal("CheckSchema accepted a version-1 system.db")
	}
	c, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if v, _ := sqlmigrate.Version(c.db); v != latest(t) {
		t.Fatalf("user_version %d, want latest %d", v, latest(t))
	}
	ids, err := c.Identities("ws_v1")
	if err != nil || len(ids) != 1 || ids[0].Principal != "ann" || ids[0].Name != "" {
		t.Fatalf("identities: %+v %v", ids, err)
	}
	if err := CheckSchema(path); err != nil {
		t.Fatalf("CheckSchema after open: %v", err)
	}
}

// The name claim is stored at the first sign-in, trimmed and capped,
// refreshed when it changes, kept when absent, and an unchanged sign-in
// writes nothing.
func TestResolveIdentityName(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	ann, err := c.CreateIdentity(ServerAdmin, w.ID, "ann@example.com", "ann", model.ScopeWrite)
	if err != nil {
		t.Fatal(err)
	}
	// Count every write to identities, from any pooled connection.
	for _, q := range []string{
		`CREATE TABLE identity_writes (n INTEGER)`,
		`CREATE TRIGGER count_identity_writes AFTER UPDATE ON identities BEGIN INSERT INTO identity_writes VALUES (1); END`,
	} {
		if _, err := c.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	writes := func() (n int) {
		t.Helper()
		if err := c.db.QueryRow(`SELECT count(*) FROM identity_writes`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	name := func() string {
		t.Helper()
		ids, err := c.Identities(w.ID)
		if err != nil || len(ids) != 1 {
			t.Fatalf("identities: %+v %v", ids, err)
		}
		return ids[0].Name
	}
	const iss = "https://idp.example"
	signIn := func(claim string) {
		t.Helper()
		if id, err := c.ResolveIdentity(iss, "sub-ann", "ann@example.com", claim, true); err != nil || id != ann.ID {
			t.Fatalf("sign-in with name %q: %q %v", claim, id, err)
		}
	}

	signIn("  Ann Example\n") // the first sign-in binds and stores it, trimmed
	if got := name(); got != "Ann Example" {
		t.Fatalf("after bind: %q", got)
	}
	n := writes()
	signIn("Ann Example") // unchanged: no write
	signIn(" Ann Example ")
	signIn("") // absent: kept, no write
	if got := name(); got != "Ann Example" || writes() != n {
		t.Fatalf("unchanged sign-ins: name %q, writes %d -> %d", got, n, writes())
	}
	signIn("Ann B. Example") // a rename at the provider
	if got := name(); got != "Ann B. Example" || writes() != n+1 {
		t.Fatalf("rename: name %q, writes %d -> %d", got, n, writes())
	}
	// Capped at 128 bytes, cut on a rune boundary.
	signIn(strings.Repeat("a", 127) + "é" + strings.Repeat("b", 50))
	if got := name(); got != strings.Repeat("a", 127) {
		t.Fatalf("capped: %q (%d bytes)", got, len(got))
	}
}

// Rotation (T-165) swaps a token's secret in one transaction: the new one
// keeps everything but the id, and the old one dies at once. Nothing else
// moves (T-169: tokens have no lineage).
func TestRotateToken(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	old, pInfo, err := c.MintToken(ServerAdmin, w.ID, "ci-bot", model.ScopeWrite, "root", "ci")
	if err != nil {
		t.Fatal(err)
	}
	sibling, _, err := c.MintToken(ServerAdmin, w.ID, "ci-bot", model.ScopeRead, "root", "")
	if err != nil {
		t.Fatal(err)
	}
	// The token's name is the agent (T-190); an unnamed token has none.
	if a, err := c.Authenticate(old); err != nil || a.Agent != "ci" { // cached as valid
		t.Fatalf("named token: %+v %v", a, err)
	}
	if a, err := c.Authenticate(sibling); err != nil || a.Agent != "" {
		t.Fatalf("unnamed token: %+v %v", a, err)
	}

	raw, info, err := c.RotateToken(ServerAdmin, w.ID, pInfo.ID)
	if err != nil {
		t.Fatal(err)
	}
	if info.ID == pInfo.ID || info.Principal != "ci-bot" || info.Scope != "write" || info.Owner != "root" || info.Name != "ci" {
		t.Fatalf("rotated: %+v (was %+v)", info, pInfo)
	}
	// Rotation keeps the name, so the agent identity carries over.
	if a, err := c.Authenticate(raw); err != nil || a.Name != "ci-bot" || a.Scope != model.ScopeWrite || a.Agent != "ci" {
		t.Fatalf("new token: %+v %v", a, err)
	}
	if _, err := c.Authenticate(old); code(err) != model.CodeUnauthorized {
		t.Fatalf("old token still works: %v", err)
	}
	if _, _, err := c.RotateToken(ServerAdmin, w.ID, pInfo.ID); code(err) != model.CodeNotFound {
		t.Fatalf("rotating a revoked token: %v", err)
	}
	if _, _, err := c.RotateToken(ServerAdmin, w.ID, "short"); code(err) != model.CodeInvalid {
		t.Fatalf("bad id: %v", err)
	}
	// Revoking the new token takes only it.
	if err := c.RevokeToken(ServerAdmin, w.ID, info.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Authenticate(sibling); err != nil {
		t.Fatalf("another token went with the rotated one: %v", err)
	}

	// Owned rotation is held to what revoke allows.
	mine, mInfo, _ := c.MintToken(ServerAdmin, w.ID, "ann", model.ScopeWrite, "ann", "")
	strong, sInfo, _ := c.MintToken(ServerAdmin, w.ID, "ann", model.ScopeAdmin, "ann", "")
	for _, tc := range []struct {
		id, owner string
		scope     model.Scope
	}{{mInfo.ID, "bob", model.ScopeAdmin}, {sInfo.ID, "ann", model.ScopeWrite}, {mInfo.ID, "", model.ScopeAdmin}} {
		if _, _, err := c.RotateOwnedToken(ServerAdmin, w.ID, tc.id, tc.owner, tc.scope); code(err) != model.CodeNotFound {
			t.Fatalf("rotate %+v: want not_found, got %v", tc, err)
		}
	}
	for _, raw := range []string{mine, strong} {
		if _, err := c.Authenticate(raw); err != nil {
			t.Fatalf("token rotated by a refused request: %v", err)
		}
	}
	if _, _, err := c.RotateOwnedToken(ServerAdmin, w.ID, mInfo.ID, "ann", model.ScopeWrite); err != nil {
		t.Fatalf("own rotation: %v", err)
	}

	// Device, MCP-client and CI tokens are replaced by their own flows.
	for _, kind := range []string{TokenDevice, TokenOAuth, TokenCI} {
		raw, ti, _ := c.MintToken(ServerAdmin, w.ID, "ann", model.ScopeWrite, "ann", "")
		if _, err := c.db.Exec(`UPDATE tokens SET kind = ? WHERE hash = ?`, kind, hashToken(raw)); err != nil {
			t.Fatal(err)
		}
		if _, _, err := c.RotateToken(ServerAdmin, w.ID, ti.ID); code(err) != model.CodeInvalid {
			t.Fatalf("rotate a %s token: %v", kind, err)
		}
	}
}

// MintOwner (T-169) says what stands behind a credential and who owns what
// it mints; the API decides whether it may.
func TestMintOwner(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	own, _, _ := c.MintToken(ServerAdmin, w.ID, "ann", model.ScopeWrite, "ann", "")
	service, _, _ := c.MintToken(ServerAdmin, w.ID, "ci-bot", model.ScopeWrite, "root", "") // root's
	server, _, _ := c.CreateToken(w.ID, "ops", model.ScopeAdmin)                            // ownerless
	sess, _, _ := c.SessionFromToken(service)
	id, err := c.CreateIdentity(ServerAdmin, w.ID, "bob@example.com", "bob", model.ScopeWrite)
	if err != nil {
		t.Fatal(err)
	}
	sso, _, _ := c.SessionFromIdentity(id.ID)
	for _, tc := range []struct{ raw, owner, method string }{
		{own, "ann", CredentialBearer},
		{service, "root", CredentialBearer},
		{server, "ops", CredentialBearer}, // no owner: its principal
		{sess, "root", SessionToken},
		{sso, "bob", SessionOIDC},
	} {
		owner, method, err := c.MintOwner(tc.raw)
		if err != nil || owner != tc.owner || method != tc.method {
			t.Fatalf("%s: %q %q %v, want %q %q", tc.raw[:6], owner, method, err, tc.owner, tc.method)
		}
	}
	// A CI token never mints; an unknown or revoked credential is no one.
	ci, _, _ := c.MintToken(ServerAdmin, w.ID, "ann", model.ScopeWrite, "ann", "")
	if _, err := c.db.Exec(`UPDATE tokens SET kind = ? WHERE hash = ?`, TokenCI, hashToken(ci)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.MintOwner(ci); code(err) != model.CodeForbidden {
		t.Fatalf("CI token: %v", err)
	}
	c.DeleteSession(sso)
	for _, raw := range []string{"", "cutie_nope", "cs_nope", sso} {
		if _, _, err := c.MintOwner(raw); code(err) != model.CodeUnauthorized {
			t.Fatalf("MintOwner(%q): %v", raw, err)
		}
	}
}
