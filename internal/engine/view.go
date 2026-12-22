package engine

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

// View is the external, token-cheap representation of a ticket. Absent
// fields were either not requested or are empty/false.
type View struct {
	ID        string          `json:"id"`
	Title     string          `json:"title,omitempty"`
	Status    string          `json:"status,omitempty"`
	Category  string          `json:"category,omitempty" enum:"todo,active,done,cancelled"`
	Assignee  string          `json:"assignee,omitempty"`
	Reporter  string          `json:"reporter,omitempty" jsonschema:"who created the ticket"`
	Priority  *uint8          `json:"priority,omitempty" enum:"0,1,2,3" jsonschema:"0 is most urgent"`
	Labels    []string        `json:"labels,omitempty"`
	Ready     bool            `json:"ready,omitempty" jsonschema:"computed: open, in the ready status, nothing blocking"`
	Version   uint64          `json:"version,omitempty"`
	Body      string          `json:"body,omitempty"`
	Parent    string          `json:"parent,omitempty"`
	DependsOn []string        `json:"depends_on,omitempty"`
	BlockedBy []string        `json:"blocked_by,omitempty"`
	Unblocks  []string        `json:"unblocks,omitempty"`
	Children  []string        `json:"children,omitempty"`
	Links     []LinkView      `json:"links,omitempty"`
	Meta      json.RawMessage `json:"meta,omitempty" jsonschema:"free-form JSON"`
	Lease     *LeaseView      `json:"lease,omitempty"`
	CreatedAt *time.Time      `json:"created_at,omitempty"`
	UpdatedAt *time.Time      `json:"updated_at,omitempty"`
	Comments  []model.Comment `json:"comments,omitempty"`
	// Attachments is metadata only; download one with
	// GET /v1/tickets/{id}/attachments/{attachment}.
	Attachments []model.Attachment `json:"attachments,omitempty"`
}

// LinkView is a link on the wire: a ticket (id) or an external URL (url),
// exactly one of the two.
type LinkView struct {
	Type   string `json:"type" jsonschema:"e.g. relates, duplicates; mr for a merge/pull request"`
	Target string `json:"id,omitempty" jsonschema:"a ticket id; or set url instead"`
	URL    string `json:"url,omitempty" jsonschema:"an http(s) URL; or set id instead"`
}

type LeaseView struct {
	Holder    string    `json:"holder"`
	Agent     string    `json:"agent,omitempty" jsonschema:"which of the holder's agents holds it: the name of the token it claimed with; absent when the holder is the agent"`
	Status    string    `json:"status"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Field selection.
type Fields uint32

const (
	FTitle Fields = 1 << iota
	FStatus
	FCategory
	FAssignee
	FPriority
	FLabels
	FReady
	FVersion
	FBody
	FParent
	FDependsOn
	FBlockedBy
	FUnblocks
	FChildren
	FLinks
	FMeta
	FLease
	FTimes
	FComments // resolved by the API layer from the store
	FAttachments
	FReporter
)

var fieldNames = map[string]Fields{
	"title": FTitle, "status": FStatus, "category": FCategory, "assignee": FAssignee,
	"priority": FPriority, "labels": FLabels, "ready": FReady, "version": FVersion,
	"body": FBody, "parent": FParent, "depends_on": FDependsOn, "blocked_by": FBlockedBy,
	"unblocks": FUnblocks, "children": FChildren, "links": FLinks, "meta": FMeta,
	"lease": FLease, "created_at": FTimes, "updated_at": FTimes, "comments": FComments,
	"attachments": FAttachments, "reporter": FReporter,
}

// DefaultFields is the summary returned unless the caller asks for more.
const DefaultFields = FTitle | FStatus | FAssignee | FPriority | FLabels | FReady | FVersion

// AllFields is every field held in memory: everything except comments,
// which cost a store read. It is what "all" means in a list; a single-ticket
// read adds FComments (T-246).
const AllFields = DefaultFields | FCategory | FBody | FParent | FDependsOn | FBlockedBy |
	FUnblocks | FChildren | FLinks | FMeta | FLease | FTimes | FAttachments | FReporter

// ExportFields is an export line (GET /v1/export): every stored field, plus
// category for mapping statuses, without what is computed or held only
// while work is in flight (ready, blocked_by, unblocks, children, lease,
// version). The API layer adds comments.
const ExportFields = FTitle | FStatus | FCategory | FAssignee | FReporter | FPriority | FLabels |
	FBody | FParent | FDependsOn | FLinks | FMeta | FTimes | FAttachments

// ParseFields parses "title,body", "+body" (default plus), or "all", which
// selects all: AllFields, plus FComments on a single-ticket read.
func ParseFields(s string, all Fields) (Fields, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return DefaultFields, nil
	}
	var f Fields
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		switch {
		case part == "":
		case part == "all":
			f |= all
		case part == "default":
			f |= DefaultFields
		case part == "id":
		case strings.HasPrefix(part, "+"):
			v, ok := fieldNames[part[1:]]
			if !ok {
				return 0, model.Invalid("unknown field %q", part[1:])
			}
			f |= DefaultFields | v
		default:
			v, ok := fieldNames[part]
			if !ok {
				return 0, model.Invalid("unknown field %q", part).WithHint("use all, default, +field, or a comma list")
			}
			f |= v
		}
	}
	return f, nil
}

// view renders t with the requested fields. Caller holds at least RLock.
func (s *State) view(t *model.Ticket, f Fields) View {
	v := View{ID: s.id(t.N)}
	if f&FTitle != 0 {
		v.Title = t.Title
	}
	if f&FStatus != 0 {
		v.Status = s.statusName(t.StatusID)
	}
	if f&FCategory != 0 {
		v.Category = s.statuses[t.StatusID].Category.String()
	}
	if f&FAssignee != 0 {
		v.Assignee = t.Assignee
	}
	if f&FReporter != 0 {
		v.Reporter = t.Reporter
	}
	if f&FPriority != 0 {
		p := t.Priority
		v.Priority = &p
	}
	if f&FLabels != 0 {
		v.Labels = s.labelSet(t.Labels)
	}
	if f&FReady != 0 {
		v.Ready = s.isReady(t.N)
	}
	if f&FVersion != 0 {
		v.Version = t.Version
	}
	if f&FBody != 0 {
		v.Body = t.Body
	}
	if f&FParent != 0 {
		v.Parent = s.id(t.Parent)
	}
	if f&FDependsOn != 0 {
		v.DependsOn = s.ids(t.DependsOn)
	}
	if f&FBlockedBy != 0 {
		v.BlockedBy = s.ids(s.openDepIDs(t.N))
	}
	if f&FUnblocks != 0 {
		v.Unblocks = s.ids(s.unblocks[t.N])
	}
	if f&FChildren != 0 {
		v.Children = s.ids(s.children[t.N])
	}
	if f&FLinks != 0 && len(t.Links) > 0 {
		v.Links = make([]LinkView, len(t.Links))
		for i, l := range t.Links {
			v.Links[i] = s.linkView(l)
		}
	}
	if f&FMeta != 0 {
		v.Meta = t.Meta
	}
	if f&FLease != 0 {
		if l := s.leases[t.N]; l != nil {
			v.Lease = &LeaseView{Holder: l.Holder, Agent: l.Agent, Status: s.statusName(l.StatusID), ExpiresAt: l.ExpiresAt}
		}
	}
	if f&FTimes != 0 {
		c, u := t.CreatedAt, t.UpdatedAt
		v.CreatedAt, v.UpdatedAt = &c, &u
	}
	if f&FAttachments != 0 {
		// Shared: attachment lists are replaced whole, never mutated.
		v.Attachments = s.attach[t.N]
	}
	return v
}

// --- event payloads (external, name-based, replayable) --------------------

// fieldMap renders every persisted field of t; used for ticket.created.
func (s *State) fieldMap(t *model.Ticket) map[string]any {
	m := map[string]any{
		"title":     t.Title,
		"status":    s.statusName(t.StatusID),
		"status_id": t.StatusID,
		"priority":  t.Priority,
		"version":   t.Version,
	}
	if t.Body != "" {
		m["body"] = t.Body
	}
	if t.Assignee != "" {
		m["assignee"] = t.Assignee
	}
	if len(t.Labels) > 0 {
		m["labels"] = s.labelSet(t.Labels)
	}
	if t.Parent != 0 {
		m["parent"] = s.id(t.Parent)
	}
	if len(t.DependsOn) > 0 {
		m["depends_on"] = s.ids(t.DependsOn)
	}
	if len(t.Links) > 0 {
		m["links"] = s.linkViews(t.Links)
	}
	if len(t.Meta) > 0 {
		m["meta"] = t.Meta
	}
	return m
}

func (s *State) linkViews(ls []model.Link) []LinkView {
	out := make([]LinkView, len(ls))
	for i, l := range ls {
		out[i] = s.linkView(l)
	}
	return out
}

func (s *State) linkView(l model.Link) LinkView {
	if l.URL != "" {
		return LinkView{Type: l.Type, URL: l.URL}
	}
	return LinkView{Type: l.Type, Target: s.id(l.Target)}
}

// diffMap renders only the fields that changed between a and b, with b's
// values. Always includes version. Empty values are explicit (null / []).
func (s *State) diffMap(a, b *model.Ticket) map[string]any {
	m := map[string]any{"version": b.Version}
	if a.Title != b.Title {
		m["title"] = b.Title
	}
	if a.Body != b.Body {
		m["body"] = b.Body
	}
	if a.StatusID != b.StatusID {
		m["status"] = s.statusName(b.StatusID)
		m["status_id"] = b.StatusID
	}
	if a.Assignee != b.Assignee {
		m["assignee"] = b.Assignee
	}
	if a.Priority != b.Priority {
		m["priority"] = b.Priority
	}
	if !slices.Equal(a.Labels, b.Labels) {
		m["labels"] = nonNil(s.labelSet(b.Labels))
	}
	if a.Parent != b.Parent {
		m["parent"] = s.id(b.Parent)
	}
	if !slices.Equal(a.DependsOn, b.DependsOn) {
		m["depends_on"] = nonNil(s.ids(b.DependsOn))
	}
	if !slices.Equal(a.Links, b.Links) {
		m["links"] = s.linkViews(b.Links)
	}
	if !bytes.Equal(a.Meta, b.Meta) {
		if len(b.Meta) == 0 {
			m["meta"] = nil
		} else {
			m["meta"] = b.Meta
		}
	}
	return m
}

func nonNil(xs []string) []string {
	if xs == nil {
		return []string{}
	}
	return xs
}
