package engine

import (
	"sort"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

// Member is a principal that has joined the workspace. Current is false for
// a former member: removed, still named on history, never newly assigned.
type Member struct {
	Principal string `json:"principal"`
	Current   bool   `json:"current"`
}

// Membership is a principal's standing in a workspace.
type Membership uint8

const (
	NeverMember Membership = iota
	CurrentMember
	FormerMember
)

// Membership reports principal p's standing.
func (s *State) Membership(p string) Membership {
	cur, ok := s.members[p]
	switch {
	case !ok:
		return NeverMember
	case cur:
		return CurrentMember
	}
	return FormerMember
}

// IsMember reports whether p is a current member.
func (s *State) IsMember(p string) bool { return s.members[p] }

// Members lists members sorted by principal: current ones only, or with all,
// former ones too.
func (s *State) Members(all bool) []Member {
	out := make([]Member, 0, len(s.members))
	for p, cur := range s.members {
		if cur || all {
			out = append(out, Member{Principal: p, Current: cur})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Principal < out[j].Principal })
	return out
}

// HasMembers reports whether anyone has ever been a member (a member.*
// event exists).
func (s *State) HasMembers() bool { return len(s.members) > 0 }

// MemberNames lists current members' principals, sorted (nil when none).
func (s *State) MemberNames() []string {
	var out []string
	for _, m := range s.Members(false) {
		out = append(out, m.Principal)
	}
	return out
}

func (s *State) setMember(p string, current bool, present bool) {
	if !present {
		delete(s.members, p)
		return
	}
	s.members[p] = current
}

// setMember records p's standing, journaling the previous one.
func (tx *Tx) setMember(p string, current bool) {
	s := tx.s
	prev, had := s.members[p]
	s.setMember(p, current, true)
	tx.undo = append(tx.undo, func() { s.setMember(p, prev, had) })
	if tx.dirtyM == nil {
		tx.dirtyM = map[string]struct{}{}
	}
	tx.dirtyM[p] = struct{}{}
}

// HasMembers reports whether anyone has ever been a member.
func (tx *Tx) HasMembers() bool { return tx.s.HasMembers() }

// Membership reports principal p's standing within this command.
func (tx *Tx) Membership(p string) Membership { return tx.s.Membership(p) }

// AddMember makes p a current member: member.added, unless p already is
// one (then a no-op with no event). A former member is re-added; callers
// decide whether that is allowed.
func (tx *Tx) AddMember(p string) (added bool) {
	if tx.s.IsMember(p) {
		return false
	}
	tx.setMember(p, true)
	tx.emit(model.EvMemberAdded, 0, map[string]any{"principal": p})
	return true
}

// RemoveResult is what removing a member changed.
type RemoveResult struct {
	Removed    bool     `json:"removed,omitempty"`
	Unassigned []string `json:"unassigned,omitempty"`
	Released   []string `json:"released,omitempty"`
}

// RemoveMember ends p's membership: member.removed, then, in the same
// commit, p is unassigned from every open (todo or active) ticket with an
// ordinary ticket.updated, and p's leases are released. Done and cancelled
// tickets keep their assignee. A no-op unless p is a current member.
func (tx *Tx) RemoveMember(p string) (*RemoveResult, error) {
	s := tx.s
	res := &RemoveResult{}
	if !s.IsMember(p) {
		return res, nil
	}
	tx.setMember(p, false)
	tx.emit(model.EvMemberRemoved, 0, map[string]any{"principal": p})
	res.Removed = true
	if b := s.byAssignee[p]; b != nil {
		open := s.byCat[model.Todo].Clone()
		open.Or(s.byCat[model.Active])
		open.And(b)
		none := ""
		for _, n := range open.ToArray() {
			if _, err := tx.update(nil, n, &UpdateInput{Assignee: &none}); err != nil {
				return nil, err
			}
			res.Unassigned = append(res.Unassigned, s.id(n))
		}
	}
	var held []uint32
	for n, l := range s.leases {
		if l.Holder == p {
			held = append(held, n)
		}
	}
	sort.Slice(held, func(i, j int) bool { return held[i] < held[j] })
	for _, n := range held {
		tx.setLease(n, nil)
		tx.emit(model.EvLeaseReleased, n, map[string]any{"holder": p, "reason": "member_removed"})
		res.Released = append(res.Released, s.id(n))
	}
	return res, nil
}
