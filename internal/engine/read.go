package engine

import (
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

// Get renders one ticket. Caller holds RLock (via Tenant.Read).
func (s *State) Get(n uint32, f Fields) (View, error) {
	t := s.ticket(n)
	if t == nil {
		return View{}, model.NotFound("ticket %s not found", s.id(n))
	}
	return s.view(t, f), nil
}

// Ticket returns the immutable ticket snapshot (nil if absent).
func (s *State) Ticket(n uint32) *model.Ticket { return s.ticket(n) }

// Exists reports whether ticket n exists.
func (s *State) Exists(n uint32) bool { return s.ticket(n) != nil }

// Statuses returns statuses in display order.
func (s *State) Statuses() []model.Status { return s.statusList() }

// Projects returns the projects in id order. Never nil: it is sent as [] on
// a workspace that has none yet.
func (s *State) Projects() []ProjectView {
	ps := s.projectList()
	out := make([]ProjectView, len(ps))
	for i, p := range ps {
		out[i] = projectView(p)
	}
	return out
}

// LabelInfo is a label with its usage count.
type LabelInfo struct {
	Name  string `json:"name"`
	Count uint64 `json:"count"`
}

// Labels returns every known label with usage counts.
func (s *State) Labels() []LabelInfo {
	out := make([]LabelInfo, 0, len(s.labelNames))
	for id := 1; id < len(s.labelNames); id++ {
		var c uint64
		if b := s.byLabel[uint32(id)]; b != nil {
			c = b.GetCardinality()
		}
		out = append(out, LabelInfo{Name: s.labelNames[id], Count: c})
	}
	return out
}

// LabelNames returns known label names. Never nil: it is sent as the
// snapshot's labels, which must be [] (not null) on a fresh workspace.
func (s *State) LabelNames() []string {
	return append(make([]string, 0, len(s.labelNames)-1), s.labelNames[1:]...)
}

// Settings returns the external settings view.
func (s *State) Settings() SettingsView { return s.settingsView() }

// Seq is the last applied (not necessarily committed) event seq.
func (s *State) Seq() uint64 { return s.seq }

// Count returns the number of tickets.
func (s *State) Count() uint64 { return s.all.GetCardinality() }

// Snapshot exports the full state (used by rebuild verification and tests).
func (s *State) Snapshot() *Snapshot {
	snap := &Snapshot{
		Projects:      []model.Project{},
		Leases:        map[uint32]*model.Lease{},
		Labels:        append([]string(nil), s.labelNames...),
		Statuses:      s.statusList(),
		Settings:      s.settings,
		LastSeq:       s.seq,
		NextCommentID: s.nextComment,
		NextTicket:    s.nextTicket,
		CommentOwners: make([]CommentOwner, len(s.commentOwr)),

		NextAttachmentID: s.nextAttach,
	}
	for n, as := range s.attach {
		if snap.Attachments == nil {
			snap.Attachments = map[uint32][]model.Attachment{}
		}
		snap.Attachments[n] = as
	}
	// A deleted ticket's comments keep their entries in memory (commentOn
	// checks the ticket); export only live ones, as the comments table has.
	for id, r := range s.commentOwr {
		if r.n != 0 && s.ticket(r.n) != nil {
			snap.CommentOwners[id] = CommentOwner{N: r.n, Author: s.principals[r.author]}
		}
	}
	for _, p := range s.projectList() {
		snap.Projects = append(snap.Projects, *p)
	}
	for _, t := range s.tickets {
		if t != nil {
			snap.Tickets = append(snap.Tickets, t)
		}
	}
	for n, l := range s.leases {
		snap.Leases[n] = l
	}
	if len(s.members) > 0 {
		snap.Members = s.Members(true)
	}
	if len(s.agents) > 0 {
		snap.Agents = s.Agents()
	}
	snap.Outcomes = s.liveOutcomes()
	if len(s.hooks) > 0 {
		snap.Hooks = s.Hooks()
	}
	return snap
}

// Export renders every ticket q's project and status clauses match, oldest
// first, with ExportFields; ns[i] is vs[i]'s ticket number. Caller holds
// RLock.
func (s *State) Export(q *Query) (ns []uint32, vs []View, err error) {
	b, err := s.compile(q)
	if err != nil {
		return nil, nil, err
	}
	ns = b.ToArray()
	vs = make([]View, len(ns))
	for i, n := range ns {
		vs[i] = s.view(s.ticket(n), ExportFields)
	}
	return ns, vs, nil
}

// Stats summarises a workspace for dashboards and agents.
type Stats struct {
	Total      uint64            `json:"total"`
	ByStatus   map[string]uint64 `json:"by_status"`
	ByCategory map[string]uint64 `json:"by_category"`
	Ready      uint64            `json:"ready"`
	Blocked    uint64            `json:"blocked"` // open tickets with unfinished dependencies
	Leased     uint64            `json:"leased"`  // active leases
	Open       uint64            `json:"open"`    // todo + active
	Seq        uint64            `json:"cursor"`
}

func (s *State) Stats() Stats {
	st := Stats{Total: s.all.GetCardinality(), ByStatus: map[string]uint64{}, ByCategory: map[string]uint64{}, Seq: s.seq}
	for _, id := range s.order {
		if b := s.byStatus[id]; b != nil {
			st.ByStatus[s.statuses[id].Name] = b.GetCardinality()
		} else {
			st.ByStatus[s.statuses[id].Name] = 0
		}
	}
	for c, b := range s.byCat {
		st.ByCategory[model.Category(c).String()] = b.GetCardinality()
	}
	st.Open = st.ByCategory["todo"] + st.ByCategory["active"]
	st.Ready = s.readySet().GetCardinality()
	open := s.byCat[model.Todo].Clone()
	open.Or(s.byCat[model.Active])
	st.Blocked = open.AndCardinality(s.depsOpen)
	st.Leased = uint64(len(s.leases))
	return st
}

// BoardRow is one ticket in a board snapshot: every field the web UI shows
// on a card or uses to group, filter and sort, without the body.
type BoardRow struct {
	N         uint32      `json:"n"`
	ID        string      `json:"id" jsonschema:"external id, e.g. AUTH-12; parent and depends_on refer to rows by n"`
	Title     string      `json:"title"`
	StatusID  uint16      `json:"status_id"`
	Priority  uint8       `json:"priority" enum:"0,1,2,3"`
	Assignee  string      `json:"assignee,omitempty"`
	Reporter  string      `json:"reporter,omitempty" jsonschema:"who created the ticket"`
	Labels    []string    `json:"labels,omitempty"`
	Parent    uint32      `json:"parent,omitempty"`
	DependsOn []uint32    `json:"depends_on,omitempty"`
	Version   uint64      `json:"version"`
	CreatedAt time.Time   `json:"created_at"`
	UpdatedAt time.Time   `json:"updated_at"`
	Lease     *BoardLease `json:"lease,omitempty"`
}

type BoardLease struct {
	Holder string `json:"holder"`
	// Agent is which of the holder's agents holds it: the name of the token
	// it claimed with; absent when the holder is the agent (T-190).
	Agent      string    `json:"agent,omitempty"`
	StatusID   uint16    `json:"status_id"`
	AcquiredAt time.Time `json:"acquired_at"`
	// RenewedAt is the last claim or heartbeat; a client draws the lease
	// window as RenewedAt..ExpiresAt (the event's ts on the stream).
	RenewedAt time.Time `json:"renewed_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Board is a consistent snapshot of a whole workspace at Seq, for clients
// that hold the board in memory and then follow the event stream from Seq.
type Board struct {
	Seq      uint64         `json:"seq"`
	Projects []ProjectView  `json:"projects"`
	Statuses []model.Status `json:"statuses"`
	// Labels are in creation order (label id order). Ids are never reused or
	// reordered and replay reproduces them, so a label keeps its place: the UI
	// colours a key's values by their position within the key (T-192).
	Labels   []string     `json:"labels" jsonschema:"every label name, in creation order: a label keeps its place for good (the UI colours a key's values by their order within the key)"`
	Settings SettingsView `json:"settings"`
	// Members are the current members' principals (T-129).
	Members []string `json:"members,omitempty"`
	// Agents are every agent identity's avatar (T-191): an identity gets
	// one on its first lease, and agent.added on the stream adds more.
	Agents  []AgentAvatar `json:"agents,omitempty" jsonschema:"every agent identity's avatar, given once on its first lease, with its desk score (passed_today)"`
	Tickets []BoardRow    `json:"tickets"`
}

// Board exports the workspace for a board client, each agent identity with
// its score: the passed outcomes it posted at or after dayStart (T-203).
// Caller holds RLock.
func (s *State) Board(dayStart time.Time) *Board {
	b := &Board{
		Seq:      s.seq,
		Projects: s.Projects(),
		Statuses: s.statusList(),
		Labels:   s.LabelNames(),
		Settings: s.settingsView(),
		Members:  s.MemberNames(),
		Agents:   s.Agents(),
		Tickets:  make([]BoardRow, 0, s.all.GetCardinality()),
	}
	if scores := s.passedSince(dayStart); len(scores) > 0 {
		for i := range b.Agents {
			b.Agents[i].PassedToday = scores[AgentKey{b.Agents[i].Principal, b.Agents[i].Agent}]
		}
	}
	for _, t := range s.tickets {
		if t == nil {
			continue
		}
		r := BoardRow{
			N: t.N, ID: s.id(t.N), Title: t.Title, StatusID: t.StatusID, Priority: t.Priority, Assignee: t.Assignee, Reporter: t.Reporter,
			Parent: t.Parent, DependsOn: t.DependsOn, Version: t.Version,
			CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
		}
		if len(t.Labels) > 0 {
			r.Labels = s.labelSet(t.Labels)
		}
		if l := s.leases[t.N]; l != nil {
			r.Lease = &BoardLease{Holder: l.Holder, Agent: l.Agent, StatusID: l.StatusID, AcquiredAt: l.AcquiredAt, RenewedAt: l.RenewedAt, ExpiresAt: l.ExpiresAt}
		}
		b.Tickets = append(b.Tickets, r)
	}
	return b
}
