package control

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/cutie-hq/cutie/internal/model"
)

// Device sign-in (T-115): the RFC 8628 device authorization grant, run by
// qt itself. The CLI starts a grant and polls with the device code; the
// person signs in to the web UI and approves the user code there; the
// poll after approval mints a token owned by that person.

// TokenDevice is the kind of a token minted by a device sign-in.
const TokenDevice = "device"

// DeviceIdleTTL: a device token unused this long stops working.
const DeviceIdleTTL = 90 * 24 * time.Hour

// DeviceCodeTTL is how long a device sign-in waits for approval.
const DeviceCodeTTL = 10 * time.Minute

// DevicePollInterval is the shortest gap between polls a new grant allows.
// A var so tests can shorten it.
var DevicePollInterval = 5 * time.Second

// MaxDeviceGrants caps the device_grants table (T-208). Starting a sign-in
// is unauthenticated and writes a row, so without a cap a flood grows the
// system DB without limit. Grants live DeviceCodeTTL (10 minutes), so real
// sign-ins never come near it: reaching it takes ~170 requests a second
// sustained, and a full table is ~45 MB. At the cap StartDevice sweeps the
// expired grants, then refuses (unavailable) rather than evict a grant
// someone may be approving. The cap counts every row, so StartDevice counts
// the table each time. The expires_at index (control migration 0006) keeps
// that count and both prunes to tens of microseconds even on a full table;
// they run under the control DB's write lock, so a table scan there would
// stall every other system.db write during a flood.
const MaxDeviceGrants = 100_000

// slowDownStep is how much a too-early poll adds to the interval (RFC 8628
// §3.5).
const slowDownStep = 5 * time.Second

// Device name limits: the token's name is "<device> <client>", which must
// fit MaxTokenName.
const (
	maxDevice = 48
	maxClient = 15
)

// userCodeAlphabet has no vowels (no words) and no look-alike letters.
const userCodeAlphabet = "BCDFGHJKLMNPQRSTVWXZ"

// DeviceStart is a new device sign-in: the CLI keeps DeviceCode and shows
// UserCode.
type DeviceStart struct {
	DeviceCode, UserCode string
	Interval, ExpiresIn  time.Duration
}

// DeviceInfo is what the approve page shows about a pending sign-in, so
// the person can tell it is theirs.
type DeviceInfo struct {
	UserCode  string    `json:"user_code"`
	Device    string    `json:"device" jsonschema:"the machine, as the CLI named it (e.g. user@host)"`
	Client    string    `json:"client" jsonschema:"the program asking, e.g. qt-cli"`
	IP        string    `json:"ip" jsonschema:"the address the request came from"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

func deviceLabel(s, what string, max int) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > max {
		return "", model.Invalid("%s must be 1-%d bytes", what, max)
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return "", model.Invalid("%s must be printable text", what)
		}
	}
	return s, nil
}

func newUserCode() string {
	b := make([]byte, 0, 9)
	buf := make([]byte, 1)
	for len(b) < 9 {
		if len(b) == 4 {
			b = append(b, '-')
			continue
		}
		if _, err := rand.Read(buf); err != nil {
			panic(err)
		}
		// 240 is the largest multiple of 20 in a byte: no modulo bias.
		if buf[0] < 240 {
			b = append(b, userCodeAlphabet[int(buf[0])%len(userCodeAlphabet)])
		}
	}
	return string(b)
}

// userHash hashes a user code as typed: case, dashes and spaces don't
// matter.
func userHash(code string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(code) {
		if r >= 'A' && r <= 'Z' {
			b.WriteRune(r)
		}
	}
	return hashToken("user:" + b.String())
}

// StartDevice opens a device sign-in for device (the machine) and client
// (the program), requested from ip.
func (c *Control) StartDevice(device, client, ip string) (*DeviceStart, error) {
	device, err := deviceLabel(device, "device", maxDevice)
	if err != nil {
		return nil, err
	}
	if client, err = deviceLabel(client, "client", maxClient); err != nil {
		return nil, err
	}
	now := time.Now()
	st := &DeviceStart{DeviceCode: randID("cd_", 32), Interval: DevicePollInterval, ExpiresIn: DeviceCodeTTL}
	// One transaction (writers are serialised), so the cap is exact.
	err = c.inTx(func(tx *sql.Tx) error {
		// Long-expired grants can never be redeemed; drop them here.
		if _, err := tx.Exec(`DELETE FROM device_grants WHERE expires_at <= ?`, now.Add(-time.Hour).UnixNano()); err != nil {
			return err
		}
		n, err := countRows(tx, `SELECT count(*) FROM device_grants`)
		if err != nil {
			return err
		}
		if n >= MaxDeviceGrants {
			// At the cap, every expired grant goes now, not an hour on, so
			// sign-in comes back within DeviceCodeTTL of a flood ending.
			if _, err := tx.Exec(`DELETE FROM device_grants WHERE expires_at <= ?`, now.UnixNano()); err != nil {
				return err
			}
			if n, err = countRows(tx, `SELECT count(*) FROM device_grants`); err != nil {
				return err
			}
			if n >= MaxDeviceGrants {
				return model.Errf(model.CodeUnavailable, "too many sign-ins are waiting for approval").WithHint("try again in a few minutes")
			}
		}
		for range 5 {
			st.UserCode = newUserCode()
			_, err = tx.Exec(`INSERT INTO device_grants(hash, user_hash, device, client, ip, created_at, expires_at, interval_ns, state)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'pending')`,
				hashToken(st.DeviceCode), userHash(st.UserCode), device, client, ip,
				now.UnixNano(), now.Add(DeviceCodeTTL).UnixNano(), int64(DevicePollInterval))
			if err == nil || !strings.Contains(err.Error(), "UNIQUE") {
				break
			}
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return st, nil
}

// countRows runs a count(*) query.
func countRows(tx *sql.Tx, query string) (int, error) {
	var n int
	err := tx.QueryRow(query).Scan(&n)
	return n, err
}

func noPendingDevice(code string) error {
	return model.NotFound("no pending sign-in with code %q", code).WithHint("it may have expired or been used: run qt auth login again")
}

// DeviceRequest describes a pending device sign-in by its user code.
func (c *Control) DeviceRequest(userCode string) (*DeviceInfo, error) {
	var d DeviceInfo
	var created, exp int64
	err := c.db.QueryRow(`SELECT device, client, ip, created_at, expires_at FROM device_grants WHERE user_hash = ? AND state = 'pending' AND expires_at > ?`,
		userHash(userCode), time.Now().UnixNano()).Scan(&d.Device, &d.Client, &d.IP, &created, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, noPendingDevice(userCode)
	}
	if err != nil {
		return nil, err
	}
	d.UserCode = strings.ToUpper(strings.TrimSpace(userCode))
	d.CreatedAt = time.Unix(0, created).UTC()
	d.ExpiresAt = time.Unix(0, exp).UTC()
	return &d, nil
}

// ApproveDevice approves a pending device sign-in as the browser session
// sessionRaw (by, in workspace), for a token of scope (the caller checks
// the session may grant it). The token is minted on the CLI's next poll, as
// whoever that session is then.
func (c *Control) ApproveDevice(by By, workspaceID, userCode, sessionRaw string, scope model.Scope) error {
	return c.inTx(func(tx *sql.Tx) error {
		if err := decideDevice(tx, userCode, `state = 'approved', session_hash = ?, scope = ?`, hashToken(sessionRaw), scope); err != nil {
			return err
		}
		var device, client, ip string
		if err := tx.QueryRow(`SELECT device, client, ip FROM device_grants WHERE user_hash = ?`, userHash(userCode)).Scan(&device, &client, &ip); err != nil {
			return err
		}
		return record(tx, workspaceID, by, AuditDeviceApproved, device, map[string]string{"client": client, "ip": ip, "scope": scope.String()})
	})
}

// DenyDevice refuses a pending device sign-in; the CLI's next poll is
// access_denied.
func (c *Control) DenyDevice(userCode string) error {
	return decideDevice(c.db, userCode, `state = 'denied'`)
}

func decideDevice(q execer, userCode, set string, args ...any) error {
	res, err := q.Exec(`UPDATE device_grants SET `+set+` WHERE user_hash = ? AND state = 'pending' AND expires_at > ?`,
		append(args, userHash(userCode), time.Now().UnixNano())...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return noPendingDevice(userCode)
	}
	return nil
}

// PollDevice is the CLI's poll. Once approved it mints the token (raw,
// returned once) and ends the grant; until then it answers with the RFC
// 8628 codes authorization_pending, slow_down, access_denied or
// expired_token.
func (c *Control) PollDevice(deviceCode string) (string, *TokenInfo, error) {
	h := hashToken(deviceCode)
	tx, err := c.db.Begin()
	if err != nil {
		return "", nil, err
	}
	defer tx.Rollback()
	var state, device, client, sess string
	var exp, interval, polled int64
	var scope model.Scope
	err = tx.QueryRow(`SELECT state, device, client, expires_at, interval_ns, coalesce(polled_at, 0), coalesce(session_hash, ''), coalesce(scope, 0)
		FROM device_grants WHERE hash = ?`, h).Scan(&state, &device, &client, &exp, &interval, &polled, &sess, &scope)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, model.Errf(model.CodeExpiredToken, "this sign-in expired or was already used").WithHint("run qt auth login again")
	}
	if err != nil {
		return "", nil, err
	}
	now := time.Now()
	// end deletes the grant and commits, then returns e.
	end := func(e error) (string, *TokenInfo, error) {
		if _, err := tx.Exec(`DELETE FROM device_grants WHERE hash = ?`, h); err != nil {
			return "", nil, err
		}
		if err := tx.Commit(); err != nil {
			return "", nil, err
		}
		return "", nil, e
	}
	if now.UnixNano() >= exp {
		return end(model.Errf(model.CodeExpiredToken, "this sign-in expired before it was approved").WithHint("run qt auth login again"))
	}
	if polled != 0 && now.UnixNano()-polled < interval {
		interval += int64(slowDownStep)
		if _, err := tx.Exec(`UPDATE device_grants SET polled_at = ?, interval_ns = ? WHERE hash = ?`, now.UnixNano(), interval, h); err != nil {
			return "", nil, err
		}
		if err := tx.Commit(); err != nil {
			return "", nil, err
		}
		return "", nil, model.Errf(model.CodeSlowDown, "polling too fast: wait %s between polls", time.Duration(interval)).With("interval", int(time.Duration(interval)/time.Second))
	}
	switch state {
	case "pending":
		if _, err := tx.Exec(`UPDATE device_grants SET polled_at = ? WHERE hash = ?`, now.UnixNano(), h); err != nil {
			return "", nil, err
		}
		if err := tx.Commit(); err != nil {
			return "", nil, err
		}
		return "", nil, model.Errf(model.CodeAuthPending, "waiting for approval in the browser")
	case "denied":
		return end(model.Errf(model.CodeAccessDenied, "the sign-in was denied in the browser"))
	}

	// Approved: mint as whoever the approving session is now. A session
	// that has ended (signed out, revoked, its token or person removed)
	// approves nothing.
	var a model.Actor
	var sh, method string
	var created, seen, sexp int64
	err = tx.QueryRow(liveSessions+` AND s.hash = ?`, now.UnixNano(), sess).
		Scan(&sh, &a.Workspace, &a.Name, &a.Scope, &method, &created, &seen, &sexp)
	if errors.Is(err, sql.ErrNoRows) {
		return end(model.Errf(model.CodeAccessDenied, "the browser sign-in that approved this has ended").WithHint("run qt auth login again"))
	}
	if err != nil {
		return "", nil, err
	}
	owner, err := sessionMintOwner(tx, sess, method, a.Name)
	if err != nil {
		return "", nil, err
	}
	scope = min(scope, a.Scope)
	name := device + " " + client
	// Signing in again from the same device replaces its token: the same
	// principal's, so a service sign-in from it never takes its owner's own.
	res, err := tx.Exec(`UPDATE tokens SET revoked_at = ? WHERE workspace_id = ? AND owner = ? AND principal = ? AND name = ? AND kind = ? AND revoked_at IS NULL`,
		now.UnixNano(), a.Workspace, owner, a.Name, name, TokenDevice)
	if err != nil {
		return "", nil, err
	}
	replaced, err := res.RowsAffected()
	if err != nil {
		return "", nil, err
	}
	raw, ti, err := insertToken(tx, a.Workspace, a.Name, scope, owner, name, TokenDevice)
	if err != nil {
		return "", nil, err
	}
	if err := record(tx, a.Workspace, By{Principal: a.Name, Via: "session:" + sh[:12]}, AuditTokenMinted, ti.ID,
		mintedDetail(ti, TokenDevice, map[string]string{"replaced": count(replaced)})); err != nil {
		return "", nil, err
	}
	if _, err := tx.Exec(`DELETE FROM device_grants WHERE hash = ?`, h); err != nil {
		return "", nil, err
	}
	if err := tx.Commit(); err != nil {
		return "", nil, err
	}
	if replaced > 0 {
		c.clearCache()
	}
	return raw, ti, nil
}
