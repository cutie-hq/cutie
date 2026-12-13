package api_test

import (
	"strings"
	"testing"

	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/model"
)

// Tokens are owned by the person who minted them (T-114): anyone signed in
// with SSO mints their own, at most their own scope, and manages their own;
// admins see and revoke all. Revoking a token takes only it (T-169).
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
	// The setup tokens' people, signed in with SSO.
	agent, read, admin := e.sso("agent-1", model.ScopeWrite), e.sso("viewer", model.ScopeRead), e.sso("root", model.ScopeAdmin)
	mint := func(sess, body string, want int) (string, map[string]any) {
		t.Helper()
		r := e.cookieDo(sess, "POST", "/v1/tokens", body, sameSite...)
		if r.code != want {
			t.Fatalf("mint %s: %d %s", body, r.code, r.raw)
		}
		if want != 201 {
			return "", nil
		}
		return r.body["token"].(string), r.body["info"].(map[string]any)
	}

	// A write user mints for themselves: it acts as them, they own it.
	mine, info := mint(agent, `{"scope":"write","name":"laptop"}`, 201)
	if info["principal"] != "agent-1" || info["owner"] != "agent-1" || info["name"] != "laptop" {
		t.Fatalf("self-minted: %v", info)
	}
	if r := e.do(mine, "GET", "/v1/me", nil); r.body["principal"] != "agent-1" || r.body["scope"] != "write" || r.body["local"] != nil {
		t.Fatalf("acts as: %s", r.raw)
	}
	// Capped at their own scope; no other principal.
	mint(agent, `{"scope":"admin"}`, 403)
	mint(read, `{"scope":"write"}`, 403)
	mint(agent, `{"scope":"read","principal":"someone-else"}`, 403)
	viewers, _ := mint(read, `{"scope":"read"}`, 201) // read users can too

	// An admin's service token: another principal, owned by the admin.
	svcTok, svcInfo := mint(admin, `{"scope":"write","principal":"ci-bot"}`, 201)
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
	ro, _ := mint(agent, `{"scope":"read"}`, 201)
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
	// Their own: yes, by bearer too (revoking needs no SSO sign-in).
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
	// Only those: viewer's own token is untouched by revoking another of
	// viewer's.
	if r := e.do(viewers, "GET", "/v1/me", nil); r.code != 200 {
		t.Fatalf("another token of the same principal: %d", r.code)
	}
}

// Removing a person revokes the tokens they own and every token acting as
// them, ownerless ones included (T-129), and leaves everyone else's.
func TestRemovingPersonRevokesTheirTokens(t *testing.T) {
	e := newEnv(t)
	ann, err := e.svc.Ctl.CreateIdentity(control.ServerAdmin, e.ws, "ann@example.com", "ann", model.ScopeWrite)
	if err != nil {
		t.Fatal(err)
	}
	// ann signs in and mints one for her agents; she also has a
	// server-made token.
	annSelf, _, _ := e.svc.Ctl.CreateToken(e.ws, "ann", model.ScopeWrite) // ownerless, server-made
	sess, _, err := e.svc.Ctl.SessionFromIdentity(ann.ID)
	if err != nil {
		t.Fatal(err)
	}
	r := e.cookieDo(sess, "POST", "/v1/tokens", `{"scope":"write","name":"agents"}`, sameSite...)
	if r.code != 201 {
		t.Fatalf("mint: %d %s", r.code, r.raw)
	}
	annAgents := r.body["token"].(string)
	bobs := e.cookieDo(e.sso("agent-1", model.ScopeWrite), "POST", "/v1/tokens", `{"scope":"write"}`, sameSite...).body["token"].(string)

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

// Only an SSO sign-in makes credentials (T-169): a bearer token, or a
// browser signed in with one, can't mint, rotate, or approve a device
// sign-in or an MCP client. qt serve --insecure-token-minting lets them,
// owning what they mint as the minting token's owner (its principal when it
// has none), with no lineage: revoking the minting token leaves the rest.
// Deny and revoke stay open in both modes; /v1/me says which applies.
func TestTokenMintingModes(t *testing.T) {
	for _, insecure := range []bool{false, true} {
		t.Run(map[bool]string{false: "secure", true: "insecure"}[insecure], func(t *testing.T) {
			e := newEnv(t).withMCP(true, insecure)
			ctl := e.svc.Ctl
			sess := e.signIn(t, e.agent) // a token sign-in as agent-1
			// Tokens agent-1 owns, to rotate.
			owned := func() string {
				_, ti, err := ctl.MintToken(control.ServerAdmin, e.ws, "agent-1", model.ScopeWrite, "agent-1", "")
				if err != nil {
					t.Fatal(err)
				}
				return ti.ID
			}
			app := e.register(t, appRedirect)
			q, _ := authz(app, appRedirect)
			_, user := e.startDevice(t, "agent@laptop")
			want := func(ok int) int {
				if insecure {
					return ok
				}
				return 403
			}
			for name, c := range map[string]struct {
				r    resp
				want int
			}{
				"bearer mint":          {e.do(e.agent, "POST", "/v1/tokens", `{"scope":"read"}`), want(201)},
				"bearer rotate":        {e.do(e.agent, "POST", "/v1/tokens/"+owned()+"/rotate", nil), want(200)},
				"token-session mint":   {e.cookieDo(sess, "POST", "/v1/tokens", `{"scope":"read"}`, sameSite...), want(201)},
				"token-session rotate": {e.cookieDo(sess, "POST", "/v1/tokens/"+owned()+"/rotate", nil, sameSite...), want(200)},
				"token-session device": {e.cookieDo(sess, "POST", "/v1/auth/device/"+user+"/approve", map[string]any{}, sameSite...), want(204)},
				"token-session OAuth":  {e.decide(sess, q, map[string]any{"approve": true}), want(200)},
				"token-session deny":   {e.decide(sess, first(authz(app, appRedirect)), map[string]any{}), 200},
				"bearer revoke":        {e.do(e.agent, "DELETE", "/v1/tokens/"+owned(), nil), 204},
				"token-session revoke": {e.cookieDo(sess, "DELETE", "/v1/tokens/"+owned(), nil, sameSite...), 204},
			} {
				if c.r.code != c.want {
					t.Errorf("%s: %d %s, want %d", name, c.r.code, c.r.raw, c.want)
				}
				if c.r.code == 403 && !strings.Contains(c.r.raw, "insecure-token-minting") {
					t.Errorf("%s: the refusal doesn't name the opt-in: %s", name, c.r.raw)
				}
			}

			// An SSO sign-in mints and rotates in both modes, as the person.
			sso := e.sso("ann", model.ScopeWrite)
			r := e.cookieDo(sso, "POST", "/v1/tokens", `{"scope":"write"}`, sameSite...)
			if r.code != 201 || r.body["info"].(map[string]any)["owner"] != "ann" {
				t.Fatalf("SSO mint: %d %s", r.code, r.raw)
			}
			if r := e.cookieDo(sso, "POST", "/v1/tokens/"+r.body["info"].(map[string]any)["id"].(string)+"/rotate", nil, sameSite...); r.code != 200 {
				t.Fatalf("SSO rotate: %d %s", r.code, r.raw)
			}

			// can_mint follows the same guard, on /v1/me, sign-in and the
			// snapshot; absent means false.
			canMint := func(r resp) any { return r.body["can_mint"] }
			for name, got := range map[string]any{
				"bearer":        canMint(e.do(e.agent, "GET", "/v1/me", nil)),
				"token session": canMint(e.cookieDo(sess, "GET", "/v1/me", nil)),
				"token sign-in": canMint(e.do("", "POST", "/v1/session", map[string]any{"token": e.agent}, sameSite...)),
			} {
				if want := map[bool]any{false: nil, true: true}[insecure]; got != want {
					t.Errorf("can_mint for a %s: %v, want %v", name, got, want)
				}
			}
			if got := canMint(e.cookieDo(sso, "GET", "/v1/me", nil)); got != true {
				t.Errorf("can_mint for an SSO sign-in: %v", got)
			}
			if me, _ := e.cookieDo(sso, "GET", "/v1/snapshot", nil).body["me"].(map[string]any); me["can_mint"] != true {
				t.Errorf("snapshot me for an SSO sign-in: %v", me)
			}
			if !insecure {
				return
			}

			// Insecure ownership: what a token mints is its owner's, or its
			// principal's when it has none; revoking the minter leaves it.
			bot, botInfo, _ := ctl.MintToken(control.ServerAdmin, e.ws, "ci-bot", model.ScopeWrite, "root", "")
			r = e.do(bot, "POST", "/v1/tokens", `{"scope":"write"}`)
			minted, info := r.body["token"].(string), r.body["info"].(map[string]any)
			if r.code != 201 || info["principal"] != "ci-bot" || info["owner"] != "root" {
				t.Fatalf("minted by root's service token: %d %s", r.code, r.raw)
			}
			if r := e.do(e.agent, "POST", "/v1/tokens", `{"scope":"read"}`); r.body["info"].(map[string]any)["owner"] != "agent-1" {
				t.Fatalf("minted by an ownerless token: %s", r.raw)
			}
			if r := e.do(e.admin, "DELETE", "/v1/tokens/"+botInfo.ID, nil); r.code != 204 {
				t.Fatalf("revoke the minter: %d %s", r.code, r.raw)
			}
			if r := e.do(minted, "GET", "/v1/me", nil); r.code != 200 {
				t.Fatalf("the minted token went with its minter: %d", r.code)
			}
		})
	}
}

// Rotating a token (T-165) replaces its secret in one call: the new token
// acts as the same principal with the same scope and owner, the old one is
// dead at once, and the workspace is untouched: no event, so membership,
// assignments and leases stay put. It takes an SSO sign-in, as a mint does
// (T-169).
func TestRotateToken(t *testing.T) {
	e := newEnv(t)
	admin, agent := e.sso("root", model.ScopeAdmin), e.sso("agent-1", model.ScopeWrite)
	rotate := func(sess, id string, want int) (string, map[string]any) {
		t.Helper()
		r := e.cookieDo(sess, "POST", "/v1/tokens/"+id+"/rotate", nil, sameSite...)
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

	mint := func(sess, body string) (string, map[string]any) {
		t.Helper()
		r := e.cookieDo(sess, "POST", "/v1/tokens", body, sameSite...)
		if r.code != 201 {
			t.Fatalf("mint: %d %s", r.code, r.raw)
		}
		return r.body["token"].(string), r.body["info"].(map[string]any)
	}
	bot, botInfo := mint(admin, `{"scope":"write","principal":"ci-bot","name":"ci"}`)
	other, _ := mint(admin, `{"scope":"read","principal":"ci-bot"}`)
	ticket := e.newTicket(bot, map[string]any{"title": "bot's", "assignee": "ci-bot"})
	if r := e.do(bot, "POST", "/v1/claim", map[string]any{}); r.code != 200 {
		t.Fatalf("claim: %d %s", r.code, r.raw)
	}
	before := seq()

	raw, info := rotate(admin, botInfo["id"].(string), 200)
	if info["id"] == botInfo["id"] || info["principal"] != "ci-bot" || info["scope"] != "write" || info["owner"] != "root" || info["name"] != "ci" {
		t.Fatalf("rotated: %v (was %v)", info, botInfo)
	}
	if r := e.do(raw, "GET", "/v1/me", nil); r.code != 200 || r.body["principal"] != "ci-bot" || r.body["scope"] != "write" {
		t.Fatalf("new token: %d %s", r.code, r.raw)
	}
	if r := e.do(bot, "GET", "/v1/me", nil); r.code != 401 {
		t.Fatalf("old token after rotation: %d", r.code)
	}
	if r := e.do(other, "GET", "/v1/me", nil); r.code != 200 {
		t.Fatalf("another of ci-bot's tokens: %d", r.code)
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
	r := e.do(e.admin, "GET", "/v1/tokens?all=true", nil)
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
	rotate(agent, info["id"].(string), 404)
	if r := e.do(raw, "GET", "/v1/me", nil); r.code != 200 {
		t.Fatalf("token rotated by a refused request: %d", r.code)
	}
	_, minfo := mint(agent, `{"scope":"write"}`)
	mine := minfo["id"].(string)
	if _, info := rotate(agent, mine, 200); info["principal"] != "agent-1" || info["owner"] != "agent-1" {
		t.Fatalf("own rotation: %v", info)
	}
	rotate(agent, mine, 404) // the old id is gone
	if r := e.cookieDo(agent, "POST", "/v1/tokens/"+mine+"/rotate", `{"x":1}`, sameSite...); r.code != 400 {
		t.Fatalf("rotate with a body: %d %s", r.code, r.raw)
	}
}
