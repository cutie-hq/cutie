package control

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

// approvedDevice runs a device sign-in for device, approved by a token
// sign-in as tok, and returns the minted token. (Whether a token sign-in
// may approve is the API's check, mintOwner; control mints either way.)
func approvedDevice(t *testing.T, c *Control, tok, device string, scope model.Scope) (string, *TokenInfo) {
	t.Helper()
	st, err := c.StartDevice(device, "qt-cli", "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	sess, a, err := c.SessionFromToken(tok)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ApproveDevice(ByCredential(a.Name, sess), a.Workspace, strings.ToLower(st.UserCode), sess, scope); err != nil {
		t.Fatal(err)
	}
	raw, ti, err := c.PollDevice(st.DeviceCode)
	if err != nil {
		t.Fatal(err)
	}
	return raw, ti
}

func TestDeviceGrantExpires(t *testing.T) {
	c := open(t)
	st, err := c.StartDevice("ann@laptop", "qt-cli", "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.UserCode) != 9 || st.UserCode[4] != '-' || strings.Trim(strings.ReplaceAll(st.UserCode, "-", ""), userCodeAlphabet) != "" {
		t.Fatalf("user code %q", st.UserCode)
	}
	if _, err := c.db.Exec(`UPDATE device_grants SET expires_at = ?`, time.Now().Add(-time.Second).UnixNano()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.DeviceRequest(st.UserCode); code(err) != model.CodeNotFound {
		t.Fatalf("expired code still shown: %v", err)
	}
	if _, _, err := c.PollDevice(st.DeviceCode); code(err) != model.CodeExpiredToken {
		t.Fatalf("expired grant: %v", err)
	}
	// The grant is gone; asking again is the same answer.
	if _, _, err := c.PollDevice(st.DeviceCode); code(err) != model.CodeExpiredToken {
		t.Fatalf("after expiry: %v", err)
	}
	if _, err := c.StartDevice("ann\nlaptop", "qt-cli", ""); code(err) != model.CodeInvalid {
		t.Fatalf("control character in device: %v", err)
	}
	// Display text (model.CheckDisplayName): an emoji's zero-width joiner is fine.
	if _, err := c.StartDevice("👩\u200d💻@laptop", "qt-cli", ""); err != nil {
		t.Fatalf("emoji device: %v", err)
	}
	if _, err := c.StartDevice(strings.Repeat("x", maxDevice+1), "qt-cli", ""); code(err) != model.CodeInvalid {
		t.Fatalf("long device: %v", err)
	}
}

func TestDeviceTokenIdleExpiry(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	ann, _, _ := c.CreateToken(w.ID, "ann", model.ScopeAdmin)
	raw, ti := approvedDevice(t, c, ann, "ann@laptop", model.ScopeWrite)
	if ti.Name != "ann@laptop qt-cli" || ti.Owner != "ann" || ti.Principal != "ann" || ti.Scope != "write" || ti.ExpiresAt == nil {
		t.Fatalf("device token: %+v", ti)
	}
	setUsed := func(ago time.Duration) {
		t.Helper()
		if _, err := c.db.Exec(`UPDATE tokens SET last_used_at = ? WHERE kind = 'device'`, time.Now().Add(-ago).UnixNano()); err != nil {
			t.Fatal(err)
		}
		c.clearCache()
	}
	// A use more than lastSeenEvery after the last one records it.
	setUsed(DeviceIdleTTL - time.Hour)
	if _, err := c.Authenticate(raw); err != nil {
		t.Fatalf("within the idle window: %v", err)
	}
	ts, _ := c.TokensOwnedBy(w.ID, "ann")
	if len(ts) != 1 || ts[0].ExpiresAt == nil || time.Until(*ts[0].ExpiresAt) < DeviceIdleTTL-time.Minute {
		t.Fatalf("a use should push expiry back: %+v", ts)
	}
	setUsed(DeviceIdleTTL + time.Hour)
	if _, err := c.Authenticate(raw); code(err) != model.CodeUnauthorized {
		t.Fatalf("idle device token still works: %v", err)
	}
	if _, _, err := c.SessionFromToken(raw); code(err) != model.CodeUnauthorized {
		t.Fatalf("idle device token signs a browser in: %v", err)
	}
	// Idle expiry is not revocation: nothing is marked revoked.
	if ts, _ := c.TokensOwnedBy(w.ID, "ann"); ts[0].RevokedAt != nil {
		t.Fatalf("expired token marked revoked: %+v", ts[0])
	}
}

func TestDeviceReloginReplaces(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	ann, _, _ := c.CreateToken(w.ID, "ann", model.ScopeWrite)
	old, oldInfo := approvedDevice(t, c, ann, "ann@laptop", model.ScopeWrite)
	// Approved through a token sign-in (as insecure minting allows), the
	// token is owned by that token's owner, or its principal when it has
	// none (T-169).
	if oldInfo.Owner != "ann" {
		t.Fatalf("owner: %+v", oldInfo)
	}
	// Another of ann's tokens has nothing to do with the device's.
	script, _, err := c.MintToken(ServerAdmin, w.ID, "ann", model.ScopeRead, "ann", "script")
	if err != nil {
		t.Fatal(err)
	}
	other, _ := approvedDevice(t, c, ann, "ann@desktop", model.ScopeWrite)
	// Asking for more than the approver has yields the approver's scope.
	fresh, ti := approvedDevice(t, c, ann, "ann@laptop", model.ScopeAdmin)
	if ti.Scope != "write" {
		t.Fatalf("scope above the approver's: %+v", ti)
	}
	for tok, want := range map[string]bool{old: false, script: true, other: true, fresh: true} {
		if _, err := c.Authenticate(tok); (err == nil) != want {
			t.Errorf("%s: live=%v, want %v", maskRaw(tok), err == nil, want)
		}
	}
	// A token named like a device but minted by hand is not replaced.
	hand, _, _ := c.MintToken(ServerAdmin, w.ID, "ann", model.ScopeRead, "ann", "ann@laptop qt-cli")
	laptop, _ := approvedDevice(t, c, ann, "ann@laptop", model.ScopeWrite)
	if _, err := c.Authenticate(hand); err != nil {
		t.Fatalf("hand-made token was replaced: %v", err)
	}
	// A device token doesn't die with the token the approving browser
	// signed in with: tokens have no lineage.
	if err := c.RevokeToken(ServerAdmin, w.ID, hashToken(ann)[:12]); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Authenticate(laptop); err != nil {
		t.Fatalf("device token went with its approver's token: %v", err)
	}

	// Approved through a sign-in with root's service token, the device
	// token acts as the service principal and is root's. It replaces only
	// ci-bot's token from that device, never root's own from it.
	root, _, _ := c.CreateToken(w.ID, "root", model.ScopeAdmin)
	roots, _ := approvedDevice(t, c, root, "bot@runner", model.ScopeWrite)
	bot, _, _ := c.MintToken(ServerAdmin, w.ID, "ci-bot", model.ScopeWrite, "root", "")
	if _, ti := approvedDevice(t, c, bot, "bot@runner", model.ScopeWrite); ti.Principal != "ci-bot" || ti.Owner != "root" {
		t.Fatalf("service sign-in: %+v", ti)
	}
	if _, err := c.Authenticate(roots); err != nil {
		t.Fatalf("a service sign-in replaced its owner's own device token: %v", err)
	}
	// Approved through SSO, it is the person's.
	id, _ := c.CreateIdentity(ServerAdmin, w.ID, "bob@example.com", "bob", model.ScopeWrite)
	sso, _, _ := c.SessionFromIdentity(id.ID)
	st, _ := c.StartDevice("bob@laptop", "qt-cli", "")
	if err := c.ApproveDevice(ByCredential("bob", sso), w.ID, st.UserCode, sso, model.ScopeWrite); err != nil {
		t.Fatal(err)
	}
	if _, ti, err := c.PollDevice(st.DeviceCode); err != nil || ti.Owner != "bob" || ti.Principal != "bob" {
		t.Fatalf("SSO sign-in: %+v %v", ti, err)
	}
}

func TestDeviceApprovalNeedsALiveSession(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	ann, info, _ := c.CreateToken(w.ID, "ann", model.ScopeWrite)
	st, _ := c.StartDevice("ann@laptop", "qt-cli", "")
	sess, _, _ := c.SessionFromToken(ann)
	if err := c.ApproveDevice(ByCredential("ann", sess), w.ID, st.UserCode, sess, model.ScopeWrite); err != nil {
		t.Fatal(err)
	}
	if err := c.ApproveDevice(ByCredential("ann", sess), w.ID, st.UserCode, sess, model.ScopeWrite); code(err) != model.CodeNotFound {
		t.Fatalf("a code approves once: %v", err)
	}
	// The token behind the approving session is revoked before the poll.
	if err := c.RevokeToken(ServerAdmin, w.ID, info.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.PollDevice(st.DeviceCode); code(err) != model.CodeAccessDenied {
		t.Fatalf("approval by an ended session: %v", err)
	}
}

func TestDevicePollStates(t *testing.T) {
	c := open(t)
	st, _ := c.StartDevice("ann@laptop", "qt-cli", "")
	if _, _, err := c.PollDevice(st.DeviceCode); code(err) != model.CodeAuthPending {
		t.Fatalf("first poll: %v", err)
	}
	err := func() error { _, _, err := c.PollDevice(st.DeviceCode); return err }()
	if code(err) != model.CodeSlowDown || err.(*model.Error).Extra["interval"] != int((DevicePollInterval+slowDownStep)/time.Second) {
		t.Fatalf("immediate re-poll: %v", err)
	}
	if err := c.DenyDevice(st.UserCode); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.Exec(`UPDATE device_grants SET polled_at = 1`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.PollDevice(st.DeviceCode); code(err) != model.CodeAccessDenied {
		t.Fatalf("denied: %v", err)
	}
	if _, _, err := c.PollDevice(st.DeviceCode); code(err) != model.CodeExpiredToken {
		t.Fatalf("after denial: %v", err)
	}
}

func maskRaw(tok string) string { return tok[:7] + "…" }

// seedRows inserts n rows in one transaction with stmt, whose arguments
// args(i) gives.
func seedRows(t *testing.T, c *Control, n int, stmt string, args func(i int) []any) {
	t.Helper()
	tx, err := c.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	st, err := tx.Prepare(stmt)
	if err != nil {
		t.Fatal(err)
	}
	for i := range n {
		if _, err := st.Exec(args(i)...); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func tableRows(t *testing.T, c *Control, query string) int {
	t.Helper()
	var n int
	if err := c.db.QueryRow(query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A flood of device sign-ins stops at MaxDeviceGrants rows, and sign-in
// works again once the flood's grants expire (T-208).
func TestDeviceGrantCap(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	ann, _, _ := c.CreateToken(w.ID, "ann", model.ScopeWrite)
	exp := time.Now().Add(DeviceCodeTTL).UnixNano()
	seedRows(t, c, MaxDeviceGrants-1, `INSERT INTO device_grants(hash, user_hash, device, client, ip, created_at, expires_at, interval_ns, state)
		VALUES (?, ?, 'flood', 'qt-cli', '', 0, ?, 5000000000, 'pending')`,
		func(i int) []any { return []any{fmt.Sprintf("flood%d", i), fmt.Sprintf("flooduser%d", i), exp} })
	const count = `SELECT count(*) FROM device_grants`
	if _, err := c.StartDevice("ann@laptop", "qt-cli", ""); err != nil {
		t.Fatalf("the last grant under the cap: %v", err)
	}
	for range 3 {
		if _, err := c.StartDevice("ann@laptop", "qt-cli", ""); code(err) != model.CodeUnavailable {
			t.Fatalf("past the cap: %v", err)
		}
	}
	if n := tableRows(t, c, count); n != MaxDeviceGrants {
		t.Fatalf("%d grants, want %d", n, MaxDeviceGrants)
	}
	// Once they expire (not an hour after), the flood's grants are swept at
	// the cap and a real sign-in goes through end to end.
	if _, err := c.db.Exec(`UPDATE device_grants SET expires_at = ? WHERE device = 'flood'`, time.Now().Add(-time.Second).UnixNano()); err != nil {
		t.Fatal(err)
	}
	raw, _ := approvedDevice(t, c, ann, "ann@laptop", model.ScopeWrite)
	if _, err := c.Authenticate(raw); err != nil {
		t.Fatalf("token from a sign-in after the flood: %v", err)
	}
	if n := tableRows(t, c, count); n != 1 {
		t.Fatalf("%d grants after the sweep, want 1 (the first one, still pending)", n)
	}
}
