package control

import (
	"strings"
	"testing"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

// approvedDevice runs a device sign-in for device, approved by a token
// sign-in as tok, and returns the minted token.
func approvedDevice(t *testing.T, c *Control, tok, device string, scope model.Scope) (string, *TokenInfo) {
	t.Helper()
	st, err := c.StartDevice(device, "qt-cli", "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := c.SessionFromToken(tok)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ApproveDevice(strings.ToLower(st.UserCode), sess, scope); err != nil {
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
	old, _ := approvedDevice(t, c, ann, "ann@laptop", model.ScopeWrite)
	// A token minted with the old device token dies with it.
	child, _, err := c.MintToken(w.ID, "ann", model.ScopeRead, "ann", "script", old)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := approvedDevice(t, c, ann, "ann@desktop", model.ScopeWrite)
	// Asking for more than the approver has yields the approver's scope.
	fresh, ti := approvedDevice(t, c, ann, "ann@laptop", model.ScopeAdmin)
	if ti.Scope != "write" {
		t.Fatalf("scope above the approver's: %+v", ti)
	}
	for tok, want := range map[string]bool{old: false, child: false, other: true, fresh: true} {
		if _, err := c.Authenticate(tok); (err == nil) != want {
			t.Errorf("%s: live=%v, want %v", maskRaw(tok), err == nil, want)
		}
	}
	// A token named like a device but minted by hand is not replaced.
	hand, _, _ := c.MintToken(w.ID, "ann", model.ScopeRead, "ann", "ann@laptop qt-cli", "")
	laptop, _ := approvedDevice(t, c, ann, "ann@laptop", model.ScopeWrite)
	if _, err := c.Authenticate(hand); err != nil {
		t.Fatalf("hand-made token was replaced: %v", err)
	}

	// A browser signed in with the laptop's token can't approve the
	// laptop's next sign-in, which would revoke that very token.
	st, _ := c.StartDevice("ann@laptop", "qt-cli", "")
	sess, _, _ := c.SessionFromToken(laptop)
	if err := c.ApproveDevice(st.UserCode, sess, model.ScopeWrite); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.PollDevice(st.DeviceCode); code(err) != model.CodeAccessDenied {
		t.Fatalf("approved with the token it replaces: %v", err)
	}
	if _, err := c.Authenticate(laptop); err != nil {
		t.Fatalf("refused sign-in revoked the old token: %v", err)
	}

	// A device token dies with the token the approving browser signed in with.
	if err := c.RevokeToken(w.ID, hashToken(ann)[:12]); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Authenticate(laptop); code(err) != model.CodeUnauthorized {
		t.Fatalf("device token outlived its approver's token: %v", err)
	}
}

func TestDeviceApprovalNeedsALiveSession(t *testing.T) {
	c := open(t)
	w, _ := c.CreateWorkspace("acme")
	ann, info, _ := c.CreateToken(w.ID, "ann", model.ScopeWrite)
	st, _ := c.StartDevice("ann@laptop", "qt-cli", "")
	sess, _, _ := c.SessionFromToken(ann)
	if err := c.ApproveDevice(st.UserCode, sess, model.ScopeWrite); err != nil {
		t.Fatal(err)
	}
	if err := c.ApproveDevice(st.UserCode, sess, model.ScopeWrite); code(err) != model.CodeNotFound {
		t.Fatalf("a code approves once: %v", err)
	}
	// The token behind the approving session is revoked before the poll.
	if err := c.RevokeToken(w.ID, info.ID); err != nil {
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
