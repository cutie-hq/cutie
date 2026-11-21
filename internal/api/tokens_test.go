package api_test

import (
	"testing"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

// Tokens are owned by the person who minted them (T-114): anyone mints and
// manages their own, at most their own scope; admins see and revoke all.
func TestTokenOwnership(t *testing.T) {
	e := newEnv(t)
	tokens := func(tok, query string) []map[string]any {
		t.Helper()
		r := e.do(tok, "GET", "/v1/tokens"+query, nil)
		if r.code != 200 {
			t.Fatalf("list%s: %d %s", query, r.code, r.raw)
		}
		var out []map[string]any
		for _, x := range r.body["tokens"].([]any) {
			out = append(out, x.(map[string]any))
		}
		return out
	}
	mint := func(tok, body string, want int) (string, map[string]any) {
		t.Helper()
		r := e.do(tok, "POST", "/v1/tokens", body)
		if r.code != want {
			t.Fatalf("mint %s: %d %s", body, r.code, r.raw)
		}
		if want != 201 {
			return "", nil
		}
		return r.body["token"].(string), r.body["info"].(map[string]any)
	}

	// A write user mints for themselves: it acts as them, they own it.
	mine, info := mint(e.agent, `{"scope":"write","name":"laptop"}`, 201)
	if info["principal"] != "agent-1" || info["owner"] != "agent-1" || info["name"] != "laptop" {
		t.Fatalf("self-minted: %v", info)
	}
	if r := e.do(mine, "GET", "/v1/me", nil); r.body["principal"] != "agent-1" || r.body["scope"] != "write" {
		t.Fatalf("acts as: %s", r.raw)
	}
	// Capped at their own scope; no other principal.
	mint(e.agent, `{"scope":"admin"}`, 403)
	mint(e.read, `{"scope":"write"}`, 403)
	mint(e.agent, `{"scope":"read","principal":"someone-else"}`, 403)
	viewers, _ := mint(e.read, `{"scope":"read"}`, 201) // read users can too

	// An admin's service token: another principal, owned by the admin.
	svcTok, svcInfo := mint(e.admin, `{"scope":"write","principal":"ci-bot"}`, 201)
	if svcInfo["principal"] != "ci-bot" || svcInfo["owner"] != "root" {
		t.Fatalf("service token: %v", svcInfo)
	}

	// Each sees only their own; ownerless (server-made) tokens are admin-only.
	if ts := tokens(e.agent, ""); len(ts) != 1 || ts[0]["id"] != info["id"] {
		t.Fatalf("agent's list: %v", ts)
	}
	if r := e.do(e.agent, "GET", "/v1/tokens?all=true", nil); r.code != 403 {
		t.Fatalf("non-admin all: %d", r.code)
	}
	if r := e.do(e.admin, "GET", "/v1/tokens?all=maybe", nil); r.code != 400 {
		t.Fatalf("bad all: %d", r.code)
	}
	all := tokens(e.admin, "?all=true")
	ownerless := ""
	for _, ti := range all {
		if ti["principal"] == "viewer" && ti["owner"] == nil {
			ownerless = ti["id"].(string)
		}
	}
	if len(all) != 6 || ownerless == "" { // 3 from setup + 3 minted
		t.Fatalf("admin's all: %v", all)
	}

	// A write user can't revoke someone else's token, or an ownerless one.
	for _, id := range []string{svcInfo["id"].(string), ownerless} {
		if r := e.do(e.agent, "DELETE", "/v1/tokens/"+id, nil); r.code != 404 {
			t.Fatalf("agent revoking %s: %d", id, r.code)
		}
	}
	if r := e.do(svcTok, "GET", "/v1/me", nil); r.code != 200 {
		t.Fatalf("service token after refused revoke: %d", r.code)
	}
	// Their own: yes.
	if r := e.do(e.agent, "DELETE", "/v1/tokens/"+info["id"].(string), nil); r.code != 204 {
		t.Fatalf("own revoke: %d %s", r.code, r.raw)
	}
	if r := e.do(mine, "GET", "/v1/me", nil); r.code != 401 {
		t.Fatalf("revoked token: %d", r.code)
	}
	// An admin revokes anyone's, ownerless included.
	for _, id := range []string{svcInfo["id"].(string), ownerless} {
		if r := e.do(e.admin, "DELETE", "/v1/tokens/"+id, nil); r.code != 204 {
			t.Fatalf("admin revoking %s: %d %s", id, r.code, r.raw)
		}
	}
	for _, tok := range []string{svcTok, e.read} {
		if r := e.do(tok, "GET", "/v1/me", nil); r.code != 401 {
			t.Fatalf("after admin revoke: %d", r.code)
		}
	}
	// viewer's own minted token is separate from the ownerless one.
	if r := e.do(viewers, "GET", "/v1/me", nil); r.code != 200 {
		t.Fatalf("viewer's own token: %d", r.code)
	}
}

// Removing a person revokes the tokens they own and leaves everyone
// else's, and ownerless tokens with the same principal.
func TestRemovingPersonRevokesTheirTokens(t *testing.T) {
	e := newEnv(t)
	ann, err := e.svc.Ctl.CreateIdentity(e.ws, "ann@example.com", "ann", model.ScopeWrite)
	if err != nil {
		t.Fatal(err)
	}
	// ann signs in (here: with a token of hers) and mints one for her agents.
	annSelf, _, _ := e.svc.Ctl.CreateToken(e.ws, "ann", model.ScopeWrite) // ownerless, server-made
	r := e.do(annSelf, "POST", "/v1/tokens", `{"scope":"write","name":"agents"}`)
	if r.code != 201 {
		t.Fatalf("mint: %d %s", r.code, r.raw)
	}
	annAgents := r.body["token"].(string)
	bobs := e.do(e.agent, "POST", "/v1/tokens", `{"scope":"write"}`).body["token"].(string)

	if r := e.do(e.admin, "DELETE", "/v1/identities/"+ann.ID, nil); r.code != 204 {
		t.Fatalf("remove ann: %d %s", r.code, r.raw)
	}
	if r := e.do(annAgents, "GET", "/v1/me", nil); r.code != 401 {
		t.Fatalf("ann's owned token after removal: %d", r.code)
	}
	for _, tok := range []string{annSelf, bobs, e.agent} {
		if r := e.do(tok, "GET", "/v1/me", nil); r.code != 200 {
			t.Fatalf("unrelated token after removal: %d", r.code)
		}
	}
}
