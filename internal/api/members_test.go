package api_test

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/model"
	"github.com/cutie-hq/cutie/internal/store"
	"github.com/cutie-hq/cutie/internal/tenant"
)

// people lists GET /v1/people as "principal" (current) and "principal~"
// (former, with all), plus "<email>" when known, space-separated.
func (e *env) people(all bool) string {
	e.t.Helper()
	path := "/v1/people"
	if all {
		path += "?all=true"
	}
	r := e.do(e.admin, "GET", path, nil)
	if r.code != 200 {
		e.t.Fatalf("people: %d %s", r.code, r.raw)
	}
	var out []string
	for _, p := range r.body["people"].([]any) {
		m := p.(map[string]any)
		s := m["principal"].(string)
		if m["former"] == true {
			s += "~"
		}
		if em, ok := m["email"].(string); ok {
			s += "<" + em + ">"
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

// mint has the admin mint a token for principal; it returns the raw token.
func (e *env) mint(principal, scope string) string {
	e.t.Helper()
	r := e.do(e.admin, "POST", "/v1/tokens", map[string]string{"principal": principal, "scope": scope})
	if r.code != 201 {
		e.t.Fatalf("mint %s: %d %s", principal, r.code, r.raw)
	}
	return r.body["token"].(string)
}

func (e *env) assignee(id string) string {
	e.t.Helper()
	r := e.do(e.read, "GET", "/v1/tickets/"+id, nil)
	a, _ := r.body["assignee"].(string)
	return a
}

func (e *env) newTicket(tok string, body map[string]any) string {
	e.t.Helper()
	r := e.do(tok, "POST", "/v1/tickets", body)
	if r.code != 201 {
		e.t.Fatalf("create: %d %s", r.code, r.raw)
	}
	return r.body["id"].(string)
}

// A token-only server: the load-time sync makes every token principal a
// member; an admin minting a service token adds it; an offline revoke
// (control, as `qt admin token rm`) of a principal's only token removes
// nobody; removing a member unassigns its open tickets,
// releases its leases and revokes all its tokens.
func TestMembersTokenOnly(t *testing.T) {
	e := newEnv(t)
	if got := e.people(false); got != "agent-1 root viewer" {
		t.Fatalf("members after load = %q", got)
	}
	bot := e.mint("ci-bot", "write")
	if got := e.people(false); got != "agent-1 ci-bot root viewer" {
		t.Fatalf("members after minting ci-bot = %q", got)
	}

	open := e.newTicket(bot, map[string]any{"title": "open", "assignee": "ci-bot"})
	done := e.newTicket(e.agent, map[string]any{"title": "done", "assignee": "ci-bot", "status": "done"})
	if r := e.do(bot, "POST", "/v1/claim", map[string]any{}); r.code != 200 {
		t.Fatalf("claim: %d %s", r.code, r.raw)
	}
	r := e.do(e.admin, "DELETE", "/v1/members/ci-bot", nil)
	if r.code != 200 || !strings.Contains(r.raw, `"unassigned":["`+open+`"]`) || !strings.Contains(r.raw, `"released":["`) {
		t.Fatalf("remove ci-bot: %d %s", r.code, r.raw)
	}
	if e.assignee(open) != "" || e.assignee(done) != "ci-bot" {
		t.Fatalf("assignees after removal: open %q, done %q", e.assignee(open), e.assignee(done))
	}
	if r := e.do(e.read, "GET", "/v1/stats", nil); r.body["leased"].(float64) != 0 {
		t.Fatalf("ci-bot still holds a lease: %s", r.raw)
	}
	if r := e.do(bot, "GET", "/v1/me", nil); r.code != 401 {
		t.Fatalf("ci-bot's token after removal: %d", r.code)
	}
	if got := e.people(true); !strings.Contains(got, "ci-bot~") {
		t.Fatalf("ci-bot should be a former member: %q", got)
	}
	// Removing again is a no-op; an admin mint re-adds a former service
	// principal on purpose.
	if r := e.do(e.admin, "DELETE", "/v1/members/ci-bot", nil); r.code != 200 || r.raw != "{}\n" && r.raw != "{}" {
		t.Fatalf("second removal: %d %q", r.code, r.raw)
	}
	e.mint("ci-bot", "write")
	if got := e.people(false); !strings.Contains(got, "ci-bot") {
		t.Fatalf("re-minting should re-add ci-bot: %q", got)
	}

	// Revoking root's only token offline (no sweep) leaves root a member, with its assignment.
	// (An admin token made on the server acts from here on.)
	rootTicket := e.newTicket(e.admin, map[string]any{"title": "root's", "assignee": "root"})
	ops, _, _ := e.svc.Ctl.CreateToken(e.ws, "ops", model.ScopeAdmin)
	for _, tk := range must(e.svc.Ctl.Tokens(e.ws)) {
		if tk.Principal == "root" {
			if err := e.svc.Ctl.RevokeToken(e.ws, tk.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	e.admin = ops
	if got := e.people(false); got != "agent-1 ci-bot root viewer" || e.assignee(rootTicket) != "root" {
		t.Fatalf("after revoking root's token: members %q, assignee %q", got, e.assignee(rootTicket))
	}
}

// An OIDC-style invite adds a member; removing them deletes the invite,
// ends their sessions and revokes every token acting as them, owned or not.
func TestMembersInviteAndRemove(t *testing.T) {
	e := newEnv(t)
	r := e.do(e.admin, "POST", "/v1/identities", map[string]string{"email": "ann@example.com", "principal": "ann", "scope": "write"})
	if r.code != 201 {
		t.Fatalf("invite: %d %s", r.code, r.raw)
	}
	if got := e.people(false); got != "agent-1 ann<ann@example.com> root viewer" {
		t.Fatalf("members after invite = %q", got)
	}
	server, _, _ := e.svc.Ctl.CreateToken(e.ws, "ann", model.ScopeWrite) // ownerless
	owned := e.do(server, "POST", "/v1/tokens", map[string]string{"scope": "write"}).body["token"].(string)
	sess := e.signIn(t, owned)
	ticket := e.newTicket(server, map[string]any{"title": "ann's", "assignee": "ann"})

	if r := e.do(e.admin, "DELETE", "/v1/identities/"+r.body["id"].(string), nil); r.code != 204 {
		t.Fatalf("remove ann: %d %s", r.code, r.raw)
	}
	for _, tok := range []string{server, owned} {
		if r := e.do(tok, "GET", "/v1/me", nil); r.code != 401 {
			t.Fatalf("ann's token after removal: %d", r.code)
		}
	}
	if r := e.cookieDo(sess, "GET", "/v1/me", nil); r.code != 401 {
		t.Fatalf("ann's session after removal: %d", r.code)
	}
	if r := e.do(e.admin, "GET", "/v1/identities", nil); strings.Contains(r.raw, "ann@") {
		t.Fatalf("invite left: %s", r.raw)
	}
	if e.assignee(ticket) != "" || !strings.Contains(e.people(true), "ann~") {
		t.Fatalf("after removal: assignee %q, people %q", e.assignee(ticket), e.people(true))
	}

	// A former member's principal isn't reused by a new invite, and the
	// refusal writes no invite. Re-adding them first brings the same person
	// back.
	r = e.do(e.admin, "POST", "/v1/identities", map[string]string{"email": "other@example.com", "principal": "ann", "scope": "write"})
	if r.code != 400 || !strings.Contains(r.raw, "former member") {
		t.Fatalf("invite under a former principal: %d %s", r.code, r.raw)
	}
	if r := e.do(e.admin, "GET", "/v1/identities", nil); strings.Contains(r.raw, `"ann"`) {
		t.Fatalf("refused invite wrote a row: %s", r.raw)
	}
	if r := e.do(e.admin, "POST", "/v1/members", map[string]string{"principal": "ann"}); r.code != 204 {
		t.Fatalf("re-add: %d %s", r.code, r.raw)
	}
	if r := e.do(e.admin, "POST", "/v1/identities", map[string]string{"email": "ann@example.com", "principal": "ann", "scope": "write"}); r.code != 201 {
		t.Fatalf("invite after re-add: %d %s", r.code, r.raw)
	}
}

// Removal interrupted after revoking credentials leaves a member without
// credentials, still holding assignments; removing again completes it.
func TestMembersRemovalResumes(t *testing.T) {
	e := newEnv(t)
	bot := e.mint("ci-bot", "write")
	ticket := e.newTicket(bot, map[string]any{"title": "bot's", "assignee": "ci-bot"})
	if changed, err := e.svc.Ctl.RemoveMember(e.ws, "ci-bot"); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if r := e.do(bot, "GET", "/v1/me", nil); r.code != 401 {
		t.Fatalf("token after the credential step: %d", r.code)
	}
	if !strings.Contains(e.people(false), "ci-bot") || e.assignee(ticket) != "ci-bot" {
		t.Fatalf("half-removed: people %q, assignee %q", e.people(false), e.assignee(ticket))
	}
	if r := e.do(e.admin, "DELETE", "/v1/members/ci-bot", nil); r.code != 200 || !strings.Contains(r.raw, `"removed":true`) {
		t.Fatalf("finish removal: %d %s", r.code, r.raw)
	}
	if e.assignee(ticket) != "" || strings.Contains(e.people(false), "ci-bot") {
		t.Fatalf("after finishing: assignee %q, people %q", e.assignee(ticket), e.people(false))
	}
}

// An invite or mint refused for its own input (an email already invited, a
// token name too long) adds nobody: those checks run before the event.
func TestMembersRefusedJoinAddsNobody(t *testing.T) {
	e := newEnv(t)
	if r := e.do(e.admin, "POST", "/v1/identities", map[string]string{"email": "ann@example.com", "principal": "ann", "scope": "write"}); r.code != 201 {
		t.Fatalf("invite: %d %s", r.code, r.raw)
	}
	r := e.do(e.admin, "POST", "/v1/identities", map[string]string{"email": "Ann@example.com", "principal": "annie", "scope": "write"})
	if r.code != 400 || !strings.Contains(r.raw, "already invited") {
		t.Fatalf("inviting the email again: %d %s", r.code, r.raw)
	}
	r = e.do(e.admin, "POST", "/v1/tokens", map[string]string{"principal": "ci-bot", "scope": "write", "name": strings.Repeat("x", 65)})
	if r.code != 400 || !strings.Contains(r.raw, "token name") {
		t.Fatalf("minting with a long name: %d %s", r.code, r.raw)
	}
	if got := e.people(true); got != "agent-1 ann<ann@example.com> root viewer" {
		t.Fatalf("members after refused joins = %q", got)
	}
}

// A principal whose token came from the admin CLI and that never wrote
// isn't in the log yet: it can't be assigned (T-128), and the refusal says
// how to add it. Removing it still leaves it a former member.
func TestMembersRemoveUnsyncedPrincipal(t *testing.T) {
	e := newEnv(t)
	if _, _, err := e.svc.Ctl.CreateToken(e.ws, "deploy-bot", model.ScopeWrite); err != nil {
		t.Fatal(err)
	}
	r := e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "deploy", "assignee": "deploy-bot"})
	if r.code != 422 || !strings.Contains(r.raw, `"code":"unknown_assignee"`) || !strings.Contains(r.raw, "qt member add deploy-bot") {
		t.Fatalf("assigning an unsynced principal: %d %s", r.code, r.raw)
	}
	r = e.do(e.admin, "DELETE", "/v1/members/deploy-bot", nil)
	if r.code != 200 || !strings.Contains(r.raw, `"removed":true`) {
		t.Fatalf("remove deploy-bot: %d %s", r.code, r.raw)
	}
	if !strings.Contains(e.people(true), "deploy-bot~") {
		t.Fatalf("after removal: people %q", e.people(true))
	}
}

// The load-time sync adds a credentialed non-member and nothing else: it
// never removes anyone, and a former member without credentials stays
// former.
func TestMembersReconcile(t *testing.T) {
	e := newEnv(t)
	e.mint("ci-bot", "write")
	if r := e.do(e.admin, "DELETE", "/v1/members/ci-bot", nil); r.code != 200 {
		t.Fatal(r.raw)
	}
	if _, _, err := e.svc.Ctl.CreateToken(e.ws, "late", model.ScopeWrite); err != nil { // the admin CLI: no event
		t.Fatal(err)
	}
	if strings.Contains(e.people(false), "late") {
		t.Fatal("late joined before any sync")
	}
	before := e.cursor()
	h, err := e.reg.Get(context.Background(), e.ws)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ReconcileMembers(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	r := e.do(e.read, "GET", "/v1/changes?since="+itoa(before), nil)
	evs := r.body["events"].([]any)
	if len(evs) != 1 || !strings.Contains(r.raw, `"type":"member.added","data":{"principal":"late"}`) {
		t.Fatalf("sync events: %s", r.raw)
	}
	if got := e.people(true); got != "agent-1 ci-bot~ late root viewer" {
		t.Fatalf("members after sync = %q", got)
	}
}

// A principal's first write adds it in the same commit, on every write
// path (attachments too); a former member's write is refused.
func TestMembersFirstWriteAndFormer(t *testing.T) {
	e := newEnv(t)
	e.newTicket(e.agent, map[string]any{"title": "t"})
	// "fresh" has a token from the admin CLI and never wrote.
	fresh, _, _ := e.svc.Ctl.CreateToken(e.ws, "fresh", model.ScopeWrite)
	if strings.Contains(e.people(false), "fresh") {
		t.Fatal("fresh is a member before writing")
	}
	if r := e.do(fresh, "PUT", "/v1/tickets/T-1/attachments?name=a.log", "abc"); r.code != 201 {
		t.Fatalf("first upload: %d %s", r.code, r.raw)
	}
	if !strings.Contains(e.people(false), "fresh") {
		t.Fatal("the first upload should add fresh")
	}
	// A write authenticated before a removal and committed after it is
	// refused, not a silent re-add. (Here: straight to the service, as the
	// removal has revoked the HTTP credential.)
	if r := e.do(e.admin, "DELETE", "/v1/members/fresh", nil); r.code != 200 {
		t.Fatal(r.raw)
	}
	a := model.Actor{Workspace: e.ws, Name: "fresh", Scope: model.ScopeWrite}
	_, err := e.svc.Write(context.Background(), a, model.ScopeWrite, "", func(tx *engine.Tx) (any, error) {
		return tx.Comment(1, "late")
	})
	if me, ok := err.(*model.Error); !ok || me.Code != model.CodeForbidden || !strings.Contains(me.Hint, "qt member add fresh") {
		t.Fatalf("former member's write: %v", err)
	}
	if _, err := e.svc.Upload(context.Background(), a, "T-1", "b.log", "text/plain", strings.NewReader("abc"), 3, ""); err == nil {
		t.Fatal("former member's upload accepted")
	}
	if strings.Contains(e.people(false), "fresh") {
		t.Fatal("a refused write re-added fresh")
	}
}

// You can't remove yourself, or leave the workspace without an admin. An
// admin token minted by root goes with root, so ops (acting with it) can't
// remove root.
func TestMembersLockoutGuards(t *testing.T) {
	e := newEnv(t)
	if r := e.do(e.admin, "DELETE", "/v1/members/root", nil); r.code != 403 || !strings.Contains(r.raw, "yourself") {
		t.Fatalf("remove yourself: %d %s", r.code, r.raw)
	}
	ops := e.mint("ops", "admin") // owned by root
	r := e.do(ops, "DELETE", "/v1/members/root", nil)
	if r.code != 403 || !strings.Contains(r.raw, "no admin") || !strings.Contains(r.raw, "qt admin token add") {
		t.Fatalf("remove the last admin: %d %s", r.code, r.raw)
	}
	if r := e.do(e.agent, "DELETE", "/v1/members/viewer", nil); r.code != 403 {
		t.Fatalf("non-admin removal: %d %s", r.code, r.raw)
	}
	// With a second, independent admin, root can go.
	other, _, _ := e.svc.Ctl.CreateToken(e.ws, "other", model.ScopeAdmin)
	if r := e.do(other, "DELETE", "/v1/members/root", nil); r.code != 200 {
		t.Fatalf("remove root with another admin: %d %s", r.code, r.raw)
	}
}

// Removing an admin revokes the service tokens they minted (they own
// them): a service principal left with no credential leaves with them, in
// the same commit, unassigned (T-162). An admin re-mints to restore it.
func TestMembersRemovingAdminRemovesTheirServicePrincipals(t *testing.T) {
	e := newEnv(t)
	ann := e.mint("ann", "admin")
	r := e.do(ann, "POST", "/v1/tokens", map[string]string{"principal": "ci-bot", "scope": "write"})
	if r.code != 201 {
		t.Fatalf("ann mints ci-bot: %d %s", r.code, r.raw)
	}
	bot := r.body["token"].(string)
	ticket := e.newTicket(bot, map[string]any{"title": "bot's", "assignee": "ci-bot"})
	if r := e.do(e.admin, "DELETE", "/v1/members/ann", nil); r.code != 200 {
		t.Fatalf("remove ann: %d %s", r.code, r.raw)
	}
	if r := e.do(bot, "GET", "/v1/me", nil); r.code != 401 {
		t.Fatalf("ci-bot's token (owned by ann) after removing ann: %d", r.code)
	}
	if !strings.Contains(e.people(true), "ci-bot~") || e.assignee(ticket) != "" {
		t.Fatalf("ci-bot: people %q, assignee %q", e.people(true), e.assignee(ticket))
	}
	e.mint("ci-bot", "write")
	if !strings.Contains(e.people(false), "ci-bot") {
		t.Fatalf("re-minting should re-add ci-bot: %q", e.people(false))
	}
}

// newLocalEnvAt is a local daemon's server over the board at db, with the
// load-time membership backfill wired as the daemon wires it.
func newLocalEnvAt(t *testing.T, db string) *env {
	t.Helper()
	svc := &api.Service{}
	reg, err := tenant.NewRegistry(filepath.Dir(db), tenant.Options{OnLoad: svc.ReconcileMembers, Path: func(id string) string {
		if id == "local" {
			return db
		}
		return ""
	}})
	if err != nil {
		t.Fatal(err)
	}
	svc.Reg = reg
	e := &env{t: t, reg: reg, ws: "local", svc: svc}
	e.srv = httptest.NewServer((&api.Server{Svc: svc}).LocalHandler("local", "owner"))
	t.Cleanup(func() { e.srv.Close(); reg.Close() })
	return e
}

// A local board: the first write by an actor adds them; `qt member add/rm`
// work without credentials; a removed actor is refused until re-added.
func TestMembersLocalBoard(t *testing.T) {
	e := newLocalEnvAt(t, filepath.Join(t.TempDir(), "cutie.db"))
	as := func(name string) []string { return []string{"X-Cutie-As", name} }
	if r := e.do("", "POST", "/v1/projects", map[string]string{"prefix": "T", "name": "Main"}, as("brendan")...); r.code != 201 {
		t.Fatalf("project: %d %s", r.code, r.raw)
	}
	if r := e.do("", "POST", "/v1/tickets", map[string]any{"title": "a", "assignee": "impl-1"}, as("impl-1")...); r.code != 201 {
		t.Fatalf("create: %d %s", r.code, r.raw)
	}
	if r := e.do("", "POST", "/v1/members", map[string]string{"principal": "maya"}, as("brendan")...); r.code != 204 {
		t.Fatalf("member add: %d %s", r.code, r.raw)
	}
	if got := e.people(false); got != "brendan impl-1 maya" {
		t.Fatalf("members = %q", got)
	}
	if r := e.do("", "DELETE", "/v1/members/impl-1", nil, as("brendan")...); r.code != 200 || !strings.Contains(r.raw, `"unassigned":["T-1"]`) {
		t.Fatalf("member rm: %d %s", r.code, r.raw)
	}
	r := e.do("", "POST", "/v1/tickets", map[string]any{"title": "b"}, as("impl-1")...)
	if r.code != 403 || !strings.Contains(r.raw, "qt member add impl-1") {
		t.Fatalf("removed actor's write: %d %s", r.code, r.raw)
	}
	if r := e.do("", "POST", "/v1/members", map[string]string{"principal": "impl-1"}, as("brendan")...); r.code != 204 {
		t.Fatalf("re-add: %d %s", r.code, r.raw)
	}
	if r := e.do("", "POST", "/v1/tickets", map[string]any{"title": "b"}, as("impl-1")...); r.code != 201 {
		t.Fatalf("re-added actor's write: %d %s", r.code, r.raw)
	}
}

// A local board from before membership gets every principal that ever
// wrote as a member when it loads, once.
func TestMembersLocalBackfill(t *testing.T) {
	db := filepath.Join(t.TempDir(), "cutie.db")
	sdb, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	snap, idem, _ := sdb.Load()
	tn := engine.Open("local", engine.NewState(snap), sdb, engine.Options{Idem: idem})
	for _, who := range []string{"brendan", "impl-1"} {
		a := model.Actor{Workspace: "local", Name: who, Scope: model.ScopeAdmin}
		if _, err := tn.Do(context.Background(), a, "", func(tx *engine.Tx) (any, error) {
			return tx.CreateLabels([]string{"by:" + who})
		}); err != nil {
			t.Fatal(err)
		}
	}
	tn.Close()
	sdb.Close()

	e := newLocalEnvAt(t, db)
	if got := e.people(false); got != "brendan impl-1" {
		t.Fatalf("backfilled members = %q", got)
	}
}

// "system" is the server's own actor (lease expiry, the membership sync),
// so no token, invite or member may take that name.
func TestMembersSystemReserved(t *testing.T) {
	if err := control.ValidPrincipal(engine.SystemActor.Name); err == nil {
		t.Fatalf("ValidPrincipal accepts the system actor's name %q", engine.SystemActor.Name)
	}
	e := newEnv(t)
	for _, c := range []struct {
		path string
		body map[string]string
	}{
		{"/v1/tokens", map[string]string{"principal": "system", "scope": "write"}},
		{"/v1/identities", map[string]string{"email": "s@example.com", "principal": "system", "scope": "write"}},
		{"/v1/members", map[string]string{"principal": "system"}},
	} {
		r := e.do(e.admin, "POST", c.path, c.body)
		if r.code != 400 || !strings.Contains(r.raw, `"code":"invalid"`) || !strings.Contains(r.raw, `"hint":"pick another name"`) {
			t.Fatalf("POST %s as system: %d %s", c.path, r.code, r.raw)
		}
	}
	if got := e.people(false); strings.Contains(got, "system") {
		t.Fatalf("system became a member: %q", got)
	}
}

// mintInfo has tok mint a token (for principal, unless ""); it returns the
// raw token and its id.
func (e *env) mintInfo(tok, principal string) (string, string) {
	e.t.Helper()
	body := map[string]string{"scope": "write"}
	if principal != "" {
		body["principal"] = principal
	}
	r := e.do(tok, "POST", "/v1/tokens", body)
	if r.code != 201 {
		e.t.Fatalf("mint %s: %d %s", principal, r.code, r.raw)
	}
	return r.body["token"].(string), r.body["info"].(map[string]any)["id"].(string)
}

// A service principal exists only through its credentials (T-162): a
// revoke that leaves one with none removes it, its open tickets unassigned
// and its done ones kept, whether the revoke took its token, its last CI
// policy or a token its own was minted with. People and the revoker stay.
func TestMembersLastCredentialRemoves(t *testing.T) {
	e, is, _ := ciEnv(t)
	former := func(p string) bool { return strings.Contains(e.people(true), p+"~") }
	revoke := func(tok, id string) {
		t.Helper()
		if r := e.do(tok, "DELETE", "/v1/tokens/"+id, nil); r.code != 204 {
			t.Fatalf("revoke %s: %d %s", id, r.code, r.raw)
		}
	}

	// A token: one of two keeps ci-bot; the last removes it.
	bot, botID := e.mintInfo(e.admin, "ci-bot")
	_, bot2ID := e.mintInfo(e.admin, "ci-bot")
	open := e.newTicket(bot, map[string]any{"title": "open", "assignee": "ci-bot"})
	done := e.newTicket(bot, map[string]any{"title": "done", "assignee": "ci-bot", "status": "done"})
	revoke(e.admin, bot2ID)
	if former("ci-bot") || e.assignee(open) != "ci-bot" {
		t.Fatalf("one token left: people %q, assignee %q", e.people(true), e.assignee(open))
	}
	revoke(e.admin, botID)
	if !former("ci-bot") || e.assignee(open) != "" || e.assignee(done) != "ci-bot" {
		t.Fatalf("last token: people %q, open %q, done %q", e.people(true), e.assignee(open), e.assignee(done))
	}

	// A CI policy: deleting the last removes its principal; one with a
	// token left stays.
	r := e.addPolicy(e.admin, map[string]any{"issuer": is.srv.URL})
	if r.code != 201 {
		t.Fatalf("policy: %d %s", r.code, r.raw)
	}
	ciPolicy := r.body["id"].(string)
	ciTicket := e.newTicket(e.admin, map[string]any{"title": "ci's", "assignee": "gitlab-ci"})
	r = e.addPolicy(e.admin, map[string]any{"issuer": is.srv.URL, "principal": "gh-ci", "subject": "project_path:acme/other:ref_type:branch:ref:main"})
	if r.code != 201 {
		t.Fatalf("policy: %d %s", r.code, r.raw)
	}
	ghPolicy := r.body["id"].(string)
	e.mint("gh-ci", "write")
	for _, id := range []string{ciPolicy, ghPolicy} {
		if r := e.do(e.admin, "DELETE", "/v1/ci/policies/"+id, nil); r.code != 204 {
			t.Fatalf("delete policy: %d %s", r.code, r.raw)
		}
	}
	if !former("gitlab-ci") || e.assignee(ciTicket) != "" || former("gh-ci") {
		t.Fatalf("after deleting the policies: people %q, assignee %q", e.people(true), e.assignee(ciTicket))
	}

	// A cascade: ops (an admin service token) mints deploy-bot's only
	// token; revoking ops's token revokes deploy-bot's and removes both.
	r = e.do(e.admin, "POST", "/v1/tokens", map[string]string{"principal": "ops", "scope": "admin"})
	if r.code != 201 {
		t.Fatalf("mint ops: %d %s", r.code, r.raw)
	}
	ops, opsID := r.body["token"].(string), r.body["info"].(map[string]any)["id"].(string)
	deploy, _ := e.mintInfo(ops, "deploy-bot")
	deployTicket := e.newTicket(deploy, map[string]any{"title": "deploy's", "assignee": "deploy-bot"})
	revoke(e.admin, opsID)
	if !former("deploy-bot") || !former("ops") || e.assignee(deployTicket) != "" {
		t.Fatalf("after the cascade: people %q, assignee %q", e.people(true), e.assignee(deployTicket))
	}

	// People never: an invited person's last token goes, and they stay.
	if r := e.do(e.admin, "POST", "/v1/identities", map[string]string{"email": "ann@example.com", "principal": "ann", "scope": "write"}); r.code != 201 {
		t.Fatalf("invite: %d %s", r.code, r.raw)
	}
	_, annID := e.mintInfo(e.admin, "ann")
	revoke(e.admin, annID)
	if former("ann") {
		t.Fatalf("an invited person was removed: %q", e.people(true))
	}

	// Nor the revoker: solo revokes its own (and only) token.
	solo, _, err := e.svc.Ctl.MintToken(e.ws, "solo", model.ScopeWrite, "solo", "", "")
	if err != nil {
		t.Fatal(err)
	}
	e.newTicket(solo, map[string]any{"title": "solo's", "assignee": "solo"})
	soloID := e.do(solo, "GET", "/v1/tokens", nil).body["tokens"].([]any)[0].(map[string]any)["id"].(string)
	revoke(solo, soloID)
	if former("solo") || !strings.Contains(e.people(false), "solo") {
		t.Fatalf("revoking your own last token removed you: %q", e.people(true))
	}
}

// Removal with transfer_to hands the open tickets to that member, through
// both removal routes; a bad target is refused before anything changes.
func TestMembersTransfer(t *testing.T) {
	e := newEnv(t)
	ann := e.mint("ann", "write")
	e.mint("bob", "write")
	e.mint("cal", "write")
	if r := e.do(e.admin, "DELETE", "/v1/members/cal", nil); r.code != 200 {
		t.Fatalf("remove cal: %d %s", r.code, r.raw)
	}
	todo := e.newTicket(ann, map[string]any{"title": "todo", "assignee": "ann"})
	active := e.newTicket(ann, map[string]any{"title": "active", "assignee": "ann", "status": "in_progress"})
	done := e.newTicket(ann, map[string]any{"title": "done", "assignee": "ann", "status": "done"})

	for _, bad := range []string{"ann", "cal", "nobody"} {
		r := e.do(e.admin, "DELETE", "/v1/members/ann", map[string]string{"transfer_to": bad})
		if r.code != 422 || !strings.Contains(r.raw, "unknown_assignee") {
			t.Fatalf("transfer to %q: %d %s", bad, r.code, r.raw)
		}
	}
	if e.do(ann, "GET", "/v1/me", nil).code != 200 || strings.Contains(e.people(true), "ann~") {
		t.Fatal("a refused transfer removed ann")
	}
	// Nor to a service principal whose only token the leaver minted: it
	// would leave in the same commit, unassigning what it was handed.
	eve := e.mint("eve", "admin")
	eveBot, _ := e.mintInfo(eve, "eve-bot")
	if r := e.do(e.admin, "DELETE", "/v1/members/eve", map[string]string{"transfer_to": "eve-bot"}); r.code != 422 || !strings.Contains(r.raw, "unknown_assignee") {
		t.Fatalf("transfer to eve-bot: %d %s", r.code, r.raw)
	}
	if e.do(eve, "GET", "/v1/me", nil).code != 200 || e.do(eveBot, "GET", "/v1/me", nil).code != 200 {
		t.Fatal("a refused transfer revoked a credential")
	}

	r := e.do(e.admin, "DELETE", "/v1/members/ann", map[string]string{"transfer_to": "bob"})
	if r.code != 200 || !strings.Contains(r.raw, `"transferred":["`+todo+`","`+active+`"]`) || strings.Contains(r.raw, "unassigned") {
		t.Fatalf("remove ann to bob: %d %s", r.code, r.raw)
	}
	if e.assignee(todo) != "bob" || e.assignee(active) != "bob" || e.assignee(done) != "ann" {
		t.Fatalf("assignees: %q %q %q", e.assignee(todo), e.assignee(active), e.assignee(done))
	}

	// A person, through DELETE /v1/identities/{id}.
	inv := e.do(e.admin, "POST", "/v1/identities", map[string]string{"email": "dee@example.com", "principal": "dee", "scope": "write"})
	if inv.code != 201 {
		t.Fatalf("invite: %d %s", inv.code, inv.raw)
	}
	dees := e.newTicket(e.agent, map[string]any{"title": "dee's", "assignee": "dee"})
	if r := e.do(e.admin, "DELETE", "/v1/identities/"+inv.body["id"].(string), map[string]string{"transfer_to": "bob"}); r.code != 204 {
		t.Fatalf("remove dee to bob: %d %s", r.code, r.raw)
	}
	if e.assignee(dees) != "bob" || !strings.Contains(e.people(true), "dee~") {
		t.Fatalf("after removing dee: assignee %q, people %q", e.assignee(dees), e.people(true))
	}
}
