package engine

import (
	"github.com/brendanstennett/quick-ticket/internal/model"
)

// Get renders one ticket. Caller holds RLock (via Tenant.Read).
func (s *State) Get(n uint32, f Fields) (View, error) {
	t := s.ticket(n)
	if t == nil {
		return View{}, model.NotFound("ticket %s not found", model.FormatID(n))
	}
	return s.view(t, f), nil
}

// Ticket returns the immutable ticket snapshot (nil if absent).
func (s *State) Ticket(n uint32) *model.Ticket { return s.ticket(n) }

// Exists reports whether ticket n exists.
func (s *State) Exists(n uint32) bool { return s.ticket(n) != nil }

// Statuses returns statuses in display order.
func (s *State) Statuses() []model.Status { return s.statusList() }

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

// LabelNames returns known label names (for MCP tool descriptions).
func (s *State) LabelNames() []string {
	return append([]string(nil), s.labelNames[1:]...)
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
		Leases:        map[uint32]*model.Lease{},
		Labels:        append([]string(nil), s.labelNames...),
		Statuses:      s.statusList(),
		Settings:      s.settings,
		LastSeq:       s.seq,
		NextCommentID: s.nextComment,
	}
	for _, t := range s.tickets {
		if t != nil {
			snap.Tickets = append(snap.Tickets, t)
		}
	}
	for n, l := range s.leases {
		snap.Leases[n] = l
	}
	return snap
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
