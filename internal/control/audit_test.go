package control

import (
	"strings"
	"testing"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

// lastAudit is the newest audit row in workspace ws.
func lastAudit(t *testing.T, c *Control, ws string) AuditEntry {
	t.Helper()
	es, _, err := c.Audit(ws, AuditFilter{Limit: 1})
	if err != nil || len(es) != 1 {
		t.Fatalf("audit: %v %v", es, err)
	}
	return es[0]
}

func auditCount(t *testing.T, c *Control) int {
	t.Helper()
	var n int
	if err := c.db.QueryRow(`SELECT count(*) FROM audit`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAuditRecordsWrites(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	if e := lastAudit(t, c, w.ID); e.Action != AuditWorkspaceCreated || e.Via != "qt admin" || e.Actor != "" || e.Target != "acme" {
		t.Fatalf("workspace.created: %+v", e)
	}
	root, rootInfo, _ := c.CreateToken(w.ID, "root", model.ScopeAdmin)
	if e := lastAudit(t, c, w.ID); e.Action != AuditTokenMinted || e.Via != "qt admin" || e.Target != rootInfo.ID ||
		e.Detail["principal"] != "root" || e.Detail["scope"] != "admin" || e.Detail["kind"] != "" {
		t.Fatalf("qt admin mint: %+v", e)
	}
	sess, _, _ := c.SessionFromToken(root)
	if e := lastAudit(t, c, w.ID); e.Action != AuditSessionCreated || e.Actor != "root" || e.Via != "token:"+rootInfo.ID ||
		e.Target != SessionID(sess) || e.Detail["method"] != SessionToken {
		t.Fatalf("session.created: %+v", e)
	}

	// A mint through a browser session names the session.
	by := ByCredential("root", sess)
	_, info, err := c.MintToken(by, w.ID, "ann", model.ScopeWrite, "root", "laptop")
	if err != nil {
		t.Fatal(err)
	}
	e := lastAudit(t, c, w.ID)
	if e.Action != AuditTokenMinted || e.Actor != "root" || e.Via != "session:"+SessionID(sess) || e.Target != info.ID ||
		e.Detail["principal"] != "ann" || e.Detail["owner"] != "root" || e.Detail["name"] != "laptop" || e.Detail["scope"] != "write" {
		t.Fatalf("token.minted: %+v", e)
	}

	_, rotated, err := c.RotateToken(by, w.ID, info.ID)
	if err != nil {
		t.Fatal(err)
	}
	if e := lastAudit(t, c, w.ID); e.Action != AuditTokenRotated || e.Target != info.ID || e.Detail["new"] != rotated.ID {
		t.Fatalf("token.rotated: %+v", e)
	}
	if err := c.RevokeToken(by, w.ID, rotated.ID); err != nil {
		t.Fatal(err)
	}
	if e := lastAudit(t, c, w.ID); e.Action != AuditTokenRevoked || e.Actor != "root" || e.Target != rotated.ID {
		t.Fatalf("token.revoked: %+v", e)
	}

	id, err := c.CreateIdentity(by, w.ID, "bob@example.com", "bob", model.ScopeWrite)
	if err != nil {
		t.Fatal(err)
	}
	if e := lastAudit(t, c, w.ID); e.Action != AuditMemberInvited || e.Target != "bob" || e.Detail["identity"] != id.ID || e.Detail["scope"] != "write" {
		t.Fatalf("member.invited: %+v", e)
	}
	c.MintToken(ServerAdmin, w.ID, "bob", model.ScopeWrite, "bob", "")
	if changed, err := c.RemoveMember(by, w.ID, "bob"); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if e := lastAudit(t, c, w.ID); e.Action != AuditMemberRemoved || e.Actor != "root" || e.Target != "bob" ||
		e.Detail["tokens"] != "1" || e.Detail["invites"] != "1" || e.Detail["sessions"] != "" {
		t.Fatalf("member.removed: %+v", e)
	}
	// A retry that finds nothing left writes no row.
	n := auditCount(t, c)
	if changed, err := c.RemoveMember(by, w.ID, "bob"); err != nil || changed {
		t.Fatal(changed, err)
	}
	if auditCount(t, c) != n {
		t.Fatal("a removal that changed nothing was audited")
	}
}

// A refused change writes no audit row: the row commits with the change.
func TestAuditFailedWriteRecordsNothing(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	c.CreateIdentity(ServerAdmin, w.ID, "ann@example.com", "ann", model.ScopeWrite)
	n := auditCount(t, c)
	if err := c.RevokeToken(ServerAdmin, w.ID, "deadbeefdead"); code(err) != model.CodeNotFound {
		t.Fatal(err)
	}
	if _, err := c.CreateIdentity(ServerAdmin, w.ID, "other@example.com", "ann", model.ScopeWrite); err == nil {
		t.Fatal("a second invite for ann's principal was accepted")
	}
	if err := c.RevokeSession(ServerAdmin, w.ID, "deadbeefdead"); code(err) != model.CodeNotFound {
		t.Fatal(err)
	}
	if auditCount(t, c) != n {
		t.Fatal("a refused change wrote an audit row")
	}
}

func TestAuditAppendOnly(t *testing.T) {
	c := open(t)
	c.CreateWorkspace("acme")
	if _, err := c.db.Exec(`UPDATE audit SET actor = 'mallory'`); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("update: %v", err)
	}
	if _, err := c.db.Exec(`DELETE FROM audit`); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("delete: %v", err)
	}
	if _, err := c.db.Exec(`INSERT OR REPLACE INTO audit (seq, workspace_id, at, via, action) SELECT seq, workspace_id, 0, 'x', 'x' FROM audit LIMIT 1`); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("replace: %v", err)
	}
}

func TestAuditFilterAndPaging(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	other, _ := c.CreateWorkspace("other")
	for _, p := range []string{"a1", "a2", "a3", "a4", "a5"} {
		c.MintToken(By{Principal: "root", Via: "token:000000000000"}, w.ID, p, model.ScopeRead, "root", "")
	}
	c.CreateToken(other.ID, "x", model.ScopeRead)

	// Newest first, in pages, this workspace only.
	var seen []string
	f := AuditFilter{Actor: "root", Actions: []string{AuditTokenMinted}, Limit: 2}
	for page := 0; ; page++ {
		es, next, err := c.Audit(w.ID, f)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range es {
			seen = append(seen, e.Detail["principal"])
		}
		if next == 0 {
			break
		}
		f.Before = next
		if page > 5 {
			t.Fatal("paging doesn't end")
		}
	}
	if strings.Join(seen, ",") != "a5,a4,a3,a2,a1" {
		t.Fatalf("pages: %v", seen)
	}
	if es, _, _ := c.Audit(w.ID, AuditFilter{Actions: []string{AuditWorkspaceCreated}}); len(es) != 1 || es[0].Target != "acme" {
		t.Fatalf("action filter: %+v", es)
	}
	if es, _, _ := c.Audit(w.ID, AuditFilter{Since: time.Now().Add(time.Hour)}); len(es) != 0 {
		t.Fatalf("since filter: %+v", es)
	}
}

// No audit row holds a secret or an email, whatever wrote it.
func TestAuditHoldsNoSecrets(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	var secrets []string
	keep := func(s ...string) { secrets = append(secrets, s...) }

	root, _, _ := c.CreateToken(w.ID, "root", model.ScopeAdmin)
	sess, _, _ := c.SessionFromToken(root)
	keep(root, sess)
	by := ByCredential("root", sess)
	ann, annInfo, _ := c.MintToken(by, w.ID, "ann", model.ScopeWrite, "root", "")
	rot, rotInfo, _ := c.RotateToken(by, w.ID, annInfo.ID)
	keep(ann, rot)
	c.RevokeToken(by, w.ID, rotInfo.ID)

	// A device sign-in, approved and polled.
	st, _ := c.StartDevice("root@laptop", "qt-cli", "192.0.2.1")
	if err := c.ApproveDevice(by, w.ID, st.UserCode, sess, model.ScopeWrite); err != nil {
		t.Fatal(err)
	}
	dev, _, err := c.PollDevice(st.DeviceCode)
	if err != nil {
		t.Fatal(err)
	}
	keep(st.DeviceCode, st.UserCode, dev)

	// An MCP client, approved and exchanged, then the code replayed.
	cl, oc, v := oauthCode(t, c, sess, model.ScopeWrite)
	mcp, _, err := c.ExchangeOAuthCode(oc, cl.ID, testRedirect, v)
	if err != nil {
		t.Fatal(err)
	}
	c.ExchangeOAuthCode(oc, cl.ID, testRedirect, v)
	keep(oc, v, mcp)

	// An invite, linked by an OIDC sign-in, then removed.
	const email = "Bob.Person@example.com"
	if _, err := c.CreateIdentity(by, w.ID, email, "bob", model.ScopeWrite); err != nil {
		t.Fatal(err)
	}
	idn, err := c.ResolveIdentity("https://idp.example", "sub-1", email, "Bob Person", true)
	if err != nil {
		t.Fatal(err)
	}
	bobSess, _, _ := c.SessionFromIdentity(idn)
	keep(bobSess, email, strings.ToLower(email))
	if err := c.RevokeSession(by, w.ID, SessionID(bobSess)); err != nil {
		t.Fatal(err)
	}

	// A CI job's token, then its policy removed.
	p, err := c.CreatePolicy(by, w.ID, CIPolicy{Issuer: "https://gitlab.com", Audience: "cutie", Subject: "project_path:grp/*:ref_type:branch:ref:main", Scope: "write", Principal: "ci-bot"})
	if err != nil {
		t.Fatal(err)
	}
	ci, _, err := c.MintCIToken(*p, "project_path:grp/app:ref_type:branch:ref:main")
	if err != nil {
		t.Fatal(err)
	}
	keep(ci)
	if err := c.DeletePolicy(by, w.ID, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RemoveMember(by, w.ID, "bob"); err != nil {
		t.Fatal(err)
	}

	rows, err := c.db.Query(`SELECT action, coalesce(actor, '') || ' ' || via || ' ' || coalesce(target, '') || ' ' || coalesce(detail, '') FROM audit`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	actions := map[string]bool{}
	for rows.Next() {
		var action, row string
		if err := rows.Scan(&action, &row); err != nil {
			t.Fatal(err)
		}
		actions[action] = true
		low := strings.ToLower(row)
		for _, s := range secrets {
			if strings.Contains(low, strings.ToLower(s)) {
				t.Errorf("%s row holds a secret or an email: %s", action, row)
			}
		}
		for _, prefix := range []string{TokenPrefix, SessionPrefix, "cd_", "co_", "@example.com"} {
			if strings.Contains(low, prefix) {
				t.Errorf("%s row holds %q: %s", action, prefix, row)
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	// Every action was exercised, so the sweep covered each writer.
	for _, a := range []string{AuditWorkspaceCreated, AuditTokenMinted, AuditTokenRotated, AuditTokenRevoked, AuditMemberInvited,
		AuditIdentityLinked, AuditMemberRemoved, AuditSessionCreated, AuditSessionRevoked, AuditDeviceApproved,
		AuditOAuthApproved, AuditCIPolicyAdded, AuditCIPolicyRemoved} {
		if !actions[a] {
			t.Errorf("no %s row", a)
		}
	}
}
