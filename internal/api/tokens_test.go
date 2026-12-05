package api_test

import (
	"strings"
	"testing"

	"github.com/cutie-hq/cutie/internal/model"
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

	// A read credential can't revoke its owner's write token.
	ro, _ := mint(e.agent, `{"scope":"read"}`, 201)
	if r := e.do(ro, "DELETE", "/v1/tokens/"+info["id"].(string), nil); r.code != 404 {
		t.Fatalf("read token revoking a write one: %d", r.code)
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
	// viewer's token was minted with the ownerless one, so it went with it.
	if r := e.do(viewers, "GET", "/v1/me", nil); r.code != 401 {
		t.Fatalf("token minted with a revoked one: %d", r.code)
	}
}

// Removing a person revokes the tokens they own and every token acting as
// them, ownerless ones included (T-129), and leaves everyone else's.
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
	for _, tok := range []string{annAgents, annSelf} {
		if r := e.do(tok, "GET", "/v1/me", nil); r.code != 401 {
			t.Fatalf("ann's token after removal: %d", r.code)
		}
	}
	for _, tok := range []string{bobs, e.agent} {
		if r := e.do(tok, "GET", "/v1/me", nil); r.code != 200 {
			t.Fatalf("unrelated token after removal: %d", r.code)
		}
	}
}

// A token minted with a token, directly or through a token sign-in, is
// revoked with it, down the whole chain: a leaked token can't mint its way
// past its own revocation.
func TestMintedTokensAreRevokedWithTheirParent(t *testing.T) {
	e := newEnv(t)
	mint := func(r resp) string {
		t.Helper()
		if r.code != 201 {
			t.Fatalf("mint: %d %s", r.code, r.raw)
		}
		return r.body["token"].(string)
	}
	parent, info, err := e.svc.Ctl.CreateToken(e.ws, "ann", model.ScopeWrite)
	if err != nil {
		t.Fatal(err)
	}
	child := mint(e.do(parent, "POST", "/v1/tokens", `{"scope":"write"}`))
	grandchild := mint(e.do(child, "POST", "/v1/tokens", `{"scope":"read"}`))
	viaSession := mint(e.cookieDo(e.signIn(t, parent), "POST", "/v1/tokens", map[string]any{"scope": "write"}, "Sec-Fetch-Site", "same-origin"))
	unrelated := mint(e.do(e.agent, "POST", "/v1/tokens", `{"scope":"write"}`))

	if r := e.do(e.admin, "DELETE", "/v1/tokens/"+info.ID, nil); r.code != 204 {
		t.Fatalf("revoke parent: %d %s", r.code, r.raw)
	}
	for name, tok := range map[string]string{"child": child, "grandchild": grandchild, "minted in a token session": viaSession} {
		if r := e.do(tok, "GET", "/v1/me", nil); r.code != 401 {
			t.Fatalf("%s after its parent's revocation: %d", name, r.code)
		}
	}
	if r := e.do(unrelated, "GET", "/v1/me", nil); r.code != 200 {
		t.Fatalf("unrelated token: %d", r.code)
	}
}

// Rotating a token (T-165) replaces its secret in one call: the new token
// acts as the same principal with the same scope and owner, the old one is
// dead at once, tokens minted with it keep working, and the workspace is
// untouched: no event, so membership, assignments and leases stay put.
func TestRotateToken(t *testing.T) {
	e := newEnv(t)
	rotate := func(tok, id string, want int) (string, map[string]any) {
		t.Helper()
		r := e.do(tok, "POST", "/v1/tokens/"+id+"/rotate", nil)
		if r.code != want {
			t.Fatalf("rotate %s: %d %s", id, r.code, r.raw)
		}
		if want != 200 {
			return "", nil
		}
		return r.body["token"].(string), r.body["info"].(map[string]any)
	}
	seq := func() float64 {
		t.Helper()
		return e.do(e.read, "GET", "/v1/snapshot", nil).body["seq"].(float64)
	}

	r := e.do(e.admin, "POST", "/v1/tokens", `{"scope":"write","principal":"ci-bot","name":"ci"}`)
	if r.code != 201 {
		t.Fatalf("mint: %d %s", r.code, r.raw)
	}
	bot, botInfo := r.body["token"].(string), r.body["info"].(map[string]any)
	r = e.do(bot, "POST", "/v1/tokens", `{"scope":"read"}`)
	if r.code != 201 {
		t.Fatalf("mint child: %d %s", r.code, r.raw)
	}
	child := r.body["token"].(string)
	ticket := e.newTicket(bot, map[string]any{"title": "bot's", "assignee": "ci-bot"})
	if r := e.do(bot, "POST", "/v1/claim", map[string]any{}); r.code != 200 {
		t.Fatalf("claim: %d %s", r.code, r.raw)
	}
	before := seq()

	raw, info := rotate(e.admin, botInfo["id"].(string), 200)
	if info["id"] == botInfo["id"] || info["principal"] != "ci-bot" || info["scope"] != "write" || info["owner"] != "root" || info["name"] != "ci" {
		t.Fatalf("rotated: %v (was %v)", info, botInfo)
	}
	if r := e.do(raw, "GET", "/v1/me", nil); r.code != 200 || r.body["principal"] != "ci-bot" || r.body["scope"] != "write" {
		t.Fatalf("new token: %d %s", r.code, r.raw)
	}
	if r := e.do(bot, "GET", "/v1/me", nil); r.code != 401 {
		t.Fatalf("old token after rotation: %d", r.code)
	}
	if r := e.do(child, "GET", "/v1/me", nil); r.code != 200 {
		t.Fatalf("token minted with the old one: %d", r.code)
	}
	if after := seq(); after != before {
		t.Fatalf("rotation wrote to the workspace: seq %v -> %v", before, after)
	}
	if got := e.people(false); !strings.Contains(" "+got+" ", " ci-bot ") {
		t.Fatalf("ci-bot is no longer a member: %q", got)
	}
	if r := e.do(e.read, "GET", "/v1/tickets/"+ticket+"?fields=lease", nil); e.assignee(ticket) != "ci-bot" || !strings.Contains(r.raw, `"holder":"ci-bot"`) {
		t.Fatalf("assignment or lease changed: assignee %q, %s", e.assignee(ticket), r.raw)
	}
	r = e.do(e.admin, "GET", "/v1/tokens?all=true", nil)
	listed := map[string]map[string]any{}
	for _, x := range r.body["tokens"].([]any) {
		m := x.(map[string]any)
		listed[m["id"].(string)] = m
	}
	if n := listed[info["id"].(string)]; n == nil || n["principal"] != "ci-bot" || n["scope"] != "write" || n["owner"] != "root" || n["revoked_at"] != nil {
		t.Fatalf("new token listed as %v", n)
	}
	if o := listed[botInfo["id"].(string)]; o == nil || o["revoked_at"] == nil {
		t.Fatalf("old token listed as %v", o)
	}

	// As revoke: a non-admin can't rotate someone else's token, but can rotate
	// their own.
	rotate(e.agent, info["id"].(string), 404)
	if r := e.do(raw, "GET", "/v1/me", nil); r.code != 200 {
		t.Fatalf("token rotated by a refused request: %d", r.code)
	}
	r = e.do(e.agent, "POST", "/v1/tokens", `{"scope":"write"}`)
	mine := r.body["info"].(map[string]any)["id"].(string)
	if _, info := rotate(e.agent, mine, 200); info["principal"] != "agent-1" || info["owner"] != "agent-1" {
		t.Fatalf("own rotation: %v", info)
	}
	rotate(e.agent, mine, 404) // the old id is gone
	if r := e.do(e.agent, "POST", "/v1/tokens/"+mine+"/rotate", `{"x":1}`); r.code != 400 {
		t.Fatalf("rotate with a body: %d %s", r.code, r.raw)
	}

	// As a mint: the new token is revoked with the token that rotated it.
	r = e.do(e.agent, "POST", "/v1/tokens", `{"scope":"write"}`)
	rotator, rotatorID := r.body["token"].(string), r.body["info"].(map[string]any)["id"].(string)
	r = e.do(e.agent, "POST", "/v1/tokens", `{"scope":"write"}`)
	rotated, _ := rotate(rotator, r.body["info"].(map[string]any)["id"].(string), 200)
	if r := e.do(e.agent, "DELETE", "/v1/tokens/"+rotatorID, nil); r.code != 204 {
		t.Fatalf("revoke the rotating token: %d %s", r.code, r.raw)
	}
	if r := e.do(rotated, "GET", "/v1/me", nil); r.code != 401 {
		t.Fatalf("rotated token outlived the token that rotated it: %d", r.code)
	}
}
