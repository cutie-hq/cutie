// Package model holds the core cutie domain types shared by every layer.
package model

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Category is one of the four hard-coded status categories. All system
// semantics (readiness, claiming, unblocking) key off the category.
type Category uint8

const (
	Todo Category = iota
	Active
	Done
	Cancelled
)

var categoryNames = [...]string{"todo", "active", "done", "cancelled"}

func (c Category) String() string {
	if int(c) < len(categoryNames) {
		return categoryNames[c]
	}
	return "unknown"
}

func ParseCategory(s string) (Category, error) {
	for i, n := range categoryNames {
		if n == s {
			return Category(i), nil
		}
	}
	return 0, Invalid("unknown category %q", s).WithHint("one of todo, active, done, cancelled")
}

func (c Category) MarshalJSON() ([]byte, error) { return json.Marshal(c.String()) }
func (c *Category) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	v, err := ParseCategory(s)
	*c = v
	return err
}

// Status is a team-named status mapped onto a category.
type Status struct {
	ID            uint16   `json:"id"`
	Name          string   `json:"name"`
	Category      Category `json:"category"`
	Position      int      `json:"position"`
	SatisfiesDeps bool     `json:"satisfies_deps,omitempty"`
}

// Satisfies reports whether a ticket in this status satisfies the
// dependencies of tickets that depend on it.
func (s Status) Satisfies() bool {
	return s.Category == Done || s.Category == Cancelled || s.SatisfiesDeps
}

// Link is a non-scheduling reference to another ticket (Target) or to an
// external URL (URL, e.g. a merge request): exactly one of the two is set.
type Link struct {
	Type   string `json:"type"`
	Target uint32 `json:"target,omitempty"`
	URL    string `json:"url,omitempty"`
}

// Priority bounds. 0 is most urgent.
const (
	MinPriority     = 0
	MaxPriority     = 3
	DefaultPriority = 2
)

// Project owns a ticket id prefix (AUTH in AUTH-12) and numbers its tickets
// independently. A workspace has any number of projects, flat; statuses,
// labels and permissions stay workspace-level.
type Project struct {
	ID     uint16 `json:"id"`
	Name   string `json:"name"`
	Prefix string `json:"prefix"`
	// NextNum is the next ticket number to issue. Numbers are never reused,
	// so it can exceed the highest live ticket's after a delete.
	NextNum uint32 `json:"next_num"`
}

// Ticket is immutable once published into engine state: every mutation
// produces a new *Ticket, so readers may hold a pointer outside any lock.
// N is the workspace-wide internal handle (the index of every in-memory
// structure and table key); the external id is the project's prefix and Num.
type Ticket struct {
	N          uint32          `json:"n"`
	Project    uint16          `json:"project"`
	Num        uint32          `json:"num"`
	Title      string          `json:"title"`
	Body       string          `json:"body,omitempty"`
	StatusID   uint16          `json:"status_id"`
	Assignee   string          `json:"assignee,omitempty"`
	Reporter   string          `json:"reporter,omitempty"` // ticket.created's actor; immutable
	Priority   uint8           `json:"priority"`
	Labels     []uint32        `json:"labels,omitempty"`     // sorted label ids
	Parent     uint32          `json:"parent,omitempty"`     // 0 = none
	DependsOn  []uint32        `json:"depends_on,omitempty"` // sorted
	Links      []Link          `json:"links,omitempty"`
	Meta       json.RawMessage `json:"meta,omitempty"`
	Version    uint64          `json:"version"`
	CreatedSeq uint64          `json:"created_seq"`
	UpdatedSeq uint64          `json:"updated_seq"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
}

// Clone returns a deep copy suitable for mutation.
func (t *Ticket) Clone() *Ticket {
	c := *t
	c.Labels = append([]uint32(nil), t.Labels...)
	c.DependsOn = append([]uint32(nil), t.DependsOn...)
	c.Links = append([]Link(nil), t.Links...)
	if t.Meta != nil {
		c.Meta = append(json.RawMessage(nil), t.Meta...)
	}
	return &c
}

// Lease is an active, expiring claim on a ticket for one status (stage).
type Lease struct {
	Holder string `json:"holder"`
	// Agent is the claiming actor's Agent: which of the holder's agents
	// holds it; empty when the holder is the agent.
	Agent      string    `json:"agent,omitempty"`
	StatusID   uint16    `json:"status_id"`
	AcquiredAt time.Time `json:"acquired_at"`
	// RenewedAt is the last claim or heartbeat: the lease window is
	// RenewedAt..ExpiresAt. Replay takes it from that event's ts.
	RenewedAt time.Time `json:"renewed_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Comment is an append-only note on a ticket.
type Comment struct {
	ID     uint64 `json:"id"`
	N      uint32 `json:"-"`
	Author string `json:"author"`
	// Agent is the name of the token the author posted with ("" when the
	// author is the agent), from comment.added (T-203). Comment reads leave
	// it out, as they do N and Seq, to stay terse.
	Agent string `json:"-"`
	Body  string `json:"body"`
	// Outcome, when set, is the author declaring this comment their stage's
	// result: a report to whoever drives the ticket (T-224). Empty is an
	// ordinary comment.
	Outcome   string    `json:"outcome,omitempty" enum:"passed,failed"`
	Seq       uint64    `json:"-"`
	CreatedAt time.Time `json:"created_at"`
}

// A comment's outcome: the stage it reports on passed or failed.
const (
	OutcomePassed = "passed"
	OutcomeFailed = "failed"
)

// Attachment is a file on a ticket. The bytes live in the blob store as
// Object, which belongs to this attachment alone; only this metadata is in
// memory and in the event log.
type Attachment struct {
	ID          uint64 `json:"id"`
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type"`
	SHA256      string `json:"sha256"`
	// Object is the blob store's name for the bytes. In the projection and
	// the attachment.added event (whose payload readers of the event
	// stream see), never in ticket reads.
	Object    string    `json:"-"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
}

// Event is one durable mutation in a tenant's log. Payload is the external
// (name-based) representation of what changed, sufficient for replay.
type Event struct {
	Seq     uint64          `json:"seq"`
	TS      time.Time       `json:"ts"`
	Actor   string          `json:"actor"`
	Type    string          `json:"type"`
	Ticket  uint32          `json:"-"`
	ID      string          `json:"id,omitempty"`
	Payload json.RawMessage `json:"data,omitempty"`
}

// Event types.
const (
	EvTicketCreated  = "ticket.created"
	EvTicketUpdated  = "ticket.updated"
	EvTicketDeleted  = "ticket.deleted"
	EvLeaseAcquired  = "lease.acquired"
	EvLeaseRenewed   = "lease.renewed"
	EvLeaseReleased  = "lease.released"
	EvLeaseExpired   = "lease.expired"
	EvCommentAdded   = "comment.added"
	EvCommentDeleted = "comment.deleted"
	// EvAttachmentAdded / EvAttachmentRemoved carry attachment metadata only
	// (never bytes). Removal never deletes the blob: blobs are shared by
	// identical files and swept separately (T-107).
	EvAttachmentAdded   = "attachment.added"
	EvAttachmentRemoved = "attachment.removed"
	EvStatusesSet       = "statuses.set"
	EvLabelsCreated     = "labels.created"
	EvSettingsUpdated   = "settings.updated"
	EvProjectCreated    = "project.created"
	EvProjectUpdated    = "project.updated"
	EvProjectDeleted    = "project.deleted"
	// EvMemberAdded / EvMemberRemoved record workspace membership. The
	// payload is the principal only: email, name and scope stay in the
	// control DB (T-129).
	EvMemberAdded   = "member.added"
	EvMemberRemoved = "member.removed"
	// EvAgentAdded gives an agent identity (holder principal, agent) its
	// avatar, once, just before its first lease.acquired (T-191). It has
	// no ticket.
	EvAgentAdded = "agent.added"
	// EvHookCreated / EvHookUpdated / EvHookDeleted record outbound webhook
	// configuration (T-101). The payload names the hook and its
	// destination's origin, never the full URL or the secret.
	EvHookCreated = "hook.created"
	EvHookUpdated = "hook.updated"
	EvHookDeleted = "hook.deleted"
)

// EventTypes lists every event type (documented as the Event.type enum).
var EventTypes = []string{
	EvTicketCreated, EvTicketUpdated, EvTicketDeleted,
	EvLeaseAcquired, EvLeaseRenewed, EvLeaseReleased, EvLeaseExpired,
	EvCommentAdded, EvCommentDeleted, EvAttachmentAdded, EvAttachmentRemoved, EvStatusesSet, EvLabelsCreated, EvSettingsUpdated,
	EvProjectCreated, EvProjectUpdated, EvProjectDeleted,
	EvMemberAdded, EvMemberRemoved, EvAgentAdded,
	EvHookCreated, EvHookUpdated, EvHookDeleted,
}

// Scope is a token's permission level within its workspace.
type Scope uint8

const (
	ScopeRead Scope = iota + 1
	ScopeWrite
	ScopeAdmin
)

func (s Scope) String() string {
	switch s {
	case ScopeRead:
		return "read"
	case ScopeWrite:
		return "write"
	case ScopeAdmin:
		return "admin"
	}
	return "none"
}

func ParseScope(s string) (Scope, error) {
	switch s {
	case "read":
		return ScopeRead, nil
	case "write":
		return ScopeWrite, nil
	case "admin":
		return ScopeAdmin, nil
	}
	return 0, Invalid("unknown scope %q", s).WithHint("one of read, write, admin")
}

// Actor is the authenticated principal performing an operation.
type Actor struct {
	Workspace string
	Name      string
	Scope     Scope
	// Agent is the name of the token the request authenticated with: which
	// of the principal's agents is acting, recorded on the leases it takes
	// (T-190). Empty for an unnamed token, a browser session or a local
	// board: then the principal is the agent. A label, never an authority.
	Agent string
}

func (a Actor) Can(s Scope) bool { return a.Scope >= s }

// FormatID renders a project prefix and ticket number as an external id.
func FormatID(prefix string, num uint32) string {
	return prefix + "-" + strconv.FormatUint(uint64(num), 10)
}

// SplitID parses the syntax of a ticket id: "AUTH-12", "auth-12" (prefixes
// are case-insensitive) or a bare "12" (prefix ""). Which ticket it names
// depends on the workspace's projects; see engine.State.Resolve.
func SplitID(s string) (prefix string, num uint32, err error) {
	s = strings.TrimSpace(s)
	raw := s
	if i := strings.IndexByte(s, '-'); i >= 0 {
		prefix, s = strings.ToUpper(s[:i]), s[i+1:]
		if !ValidPrefix(prefix) {
			return "", 0, Invalid("invalid ticket id %q", raw).WithHint("ids look like AUTH-12")
		}
	}
	v, perr := strconv.ParseUint(s, 10, 32)
	if perr != nil || v == 0 {
		return "", 0, Invalid("invalid ticket id %q", raw).WithHint("ids look like AUTH-12")
	}
	return prefix, uint32(v), nil
}

// MaxPrefix bounds a project prefix's length.
const MaxPrefix = 10

// ValidPrefix reports whether p is a canonical project prefix: an uppercase
// letter, then up to MaxPrefix-1 uppercase letters or digits.
func ValidPrefix(p string) bool {
	if p == "" || len(p) > MaxPrefix || p[0] < 'A' || p[0] > 'Z' {
		return false
	}
	for i := 1; i < len(p); i++ {
		if c := p[i]; !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// NormalizePrefix trims and uppercases a prefix as typed.
func NormalizePrefix(p string) string { return strings.ToUpper(strings.TrimSpace(p)) }

// Error is the single error type surfaced across the API.
type Error struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Hint    string         `json:"hint,omitempty"`
	Extra   map[string]any `json:"extra,omitempty"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func (e *Error) WithHint(h string) *Error { e.Hint = h; return e }

func (e *Error) With(k string, v any) *Error {
	if e.Extra == nil {
		e.Extra = map[string]any{}
	}
	e.Extra[k] = v
	return e
}

func newErr(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Error codes.
const (
	CodeInvalid      = "invalid"
	CodeNotFound     = "not_found"
	CodeConflict     = "version_conflict"
	CodeCycle        = "cycle"
	CodeForbidden    = "forbidden"
	CodeUnauthorized = "unauthorized"
	CodeLeaseHeld    = "lease_held"
	// CodeInUse: a delete would orphan children or unblock open dependents.
	CodeInUse        = "in_use"
	CodeNoWork       = "no_work"
	CodeUnknownLabel = "unknown_label"
	// CodeUnknownAssignee: a write named an assignee who isn't a current member.
	CodeUnknownAssignee = "unknown_assignee"
	CodeUnavailable     = "unavailable"
	CodeInternal        = "internal"
	// CodeCursorReset: the caller's change-feed cursor is not part of this
	// server's history (it was restored from a backup, or lost commits to
	// a power cut under --sync normal). Discard local state, resync from 0.
	CodeCursorReset = "cursor_reset"
	// CodeTooBroad: a full-text search matched more tickets than the cap;
	// the caller should refine it rather than act on a partial set.
	CodeTooBroad = "too_broad"
	// CodeTooLarge: an upload exceeds the per-file limit.
	CodeTooLarge = "too_large"
	// Device sign-in polling (RFC 8628 §3.5): not approved yet, polled
	// faster than the interval, the code expired or was used, the user
	// denied it.
	CodeAuthPending  = "authorization_pending"
	CodeSlowDown     = "slow_down"
	CodeExpiredToken = "expired_token"
	CodeAccessDenied = "access_denied"
)

func Invalid(f string, a ...any) *Error   { return newErr(CodeInvalid, f, a...) }
func NotFound(f string, a ...any) *Error  { return newErr(CodeNotFound, f, a...) }
func Conflict(f string, a ...any) *Error  { return newErr(CodeConflict, f, a...) }
func Forbidden(f string, a ...any) *Error { return newErr(CodeForbidden, f, a...) }
func Errf(code, f string, a ...any) *Error {
	return newErr(code, f, a...)
}
