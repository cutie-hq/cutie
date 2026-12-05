package engine

import (
	"sort"
	"strings"

	"github.com/cutie-hq/cutie/internal/model"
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
	// Transferred lists the open tickets handed to the transfer target
	// (then nothing is unassigned).
	Transferred []string `json:"transferred,omitempty"`
	Released    []string `json:"released,omitempty"`
}

// RemoveMember ends p's membership: member.removed, then, in the same
// commit, p's open (todo or active) tickets go to the member to (see
// TransferTarget; "" unassigns) with ordinary ticket.updated events, and
// p's leases are released. Done and cancelled tickets keep their assignee.
// A bad target is refused before anything changes. A no-op unless p is a
// current member.
func (tx *Tx) RemoveMember(p, to string) (*RemoveResult, error) {
	s := tx.s
	res := &RemoveResult{}
	if !s.IsMember(p) {
		return res, nil
	}
	to, err := s.TransferTarget(to, tx.actor.Name, p)
	if err != nil {
		return nil, err
	}
	tx.setMember(p, false)
	tx.emit(model.EvMemberRemoved, 0, map[string]any{"principal": p})
	res.Removed = true
	if b := s.byAssignee[p]; b != nil {
		open := s.byCat[model.Todo].Clone()
		open.Or(s.byCat[model.Active])
		open.And(b)
		for _, n := range open.ToArray() {
			if _, err := tx.update(nil, n, &UpdateInput{Assignee: &to}); err != nil {
				return nil, err
			}
			if to == "" {
				res.Unassigned = append(res.Unassigned, s.id(n))
			} else {
				res.Transferred = append(res.Transferred, s.id(n))
			}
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

// assignee resolves an assignee a write sets: me is the caller, "-" and ""
// unassign, and any other name must be a current member. cur is the
// ticket's assignee now: keeping it is never refused, so a ticket that
// predates the rule (or whose assignee has left) keeps its assignee
// through unrelated writes. Replay never calls this.
func (tx *Tx) assignee(raw, cur string) (string, error) {
	name := strings.TrimSpace(raw)
	switch name {
	case "me":
		name = tx.actor.Name
	case "-":
		name = ""
	}
	if name == "" || name == cur {
		return name, nil
	}
	return name, tx.s.assignable(name)
}

// TransferTarget resolves where removing member p sends p's open tickets:
// me is actor, "" and "-" unassign, and any other name must be a current
// member other than p (unknown_assignee otherwise).
func (s *State) TransferTarget(raw, actor, p string) (string, error) {
	name := strings.TrimSpace(raw)
	switch name {
	case "me":
		name = actor
	case "-":
		name = ""
	}
	if name == "" {
		return "", nil
	}
	if name == p {
		return "", model.Errf(model.CodeUnknownAssignee, "%s is the member being removed", name).
			With("assignee", name).WithHint("transfer to another member, or leave the target out to unassign; GET /v1/people lists members")
	}
	return name, s.assignable(name)
}

// assignable refuses a name that isn't a current member (unknown_assignee).
func (s *State) assignable(name string) error {
	if len(name) > MaxPrincipal { // before the near-match search, which is quadratic in it
		return model.Invalid("assignee longer than %d characters: no member has a name that long", MaxPrincipal)
	}
	switch s.Membership(name) {
	case CurrentMember:
		return nil
	case FormerMember:
		return model.Errf(model.CodeUnknownAssignee, "%s is no longer a member of this workspace", name).
			With("assignee", name).WithHint(s.memberHint(name))
	}
	return model.Errf(model.CodeUnknownAssignee, "no member named %q in this workspace", name).
		With("assignee", name).WithHint(s.memberHint(name))
}

// memberHint suggests the current member closest to name, if any is close.
func (s *State) memberHint(name string) string {
	const list = "GET /v1/people lists members"
	if m := s.suggestMember(name); m != "" {
		return "did you mean " + m + "? " + list
	}
	return list
}

// suggestMember returns the current member closest to name: a prefix match
// either way round, else the nearest by edit distance within a third of
// its length (at least 2). "" when nothing is close.
func (s *State) suggestMember(name string) string {
	lname := strings.ToLower(name)
	best, bestD := "", 1<<30
	for p, cur := range s.members {
		if !cur || p == name {
			continue
		}
		lp := strings.ToLower(p)
		d := osaDistance(lname, lp)
		if lname != "" && (strings.HasPrefix(lp, lname) || strings.HasPrefix(lname, lp)) {
			d = 0
		}
		if d < bestD || (d == bestD && p < best) {
			best, bestD = p, d
		}
	}
	if bestD <= max(2, len(name)/3) {
		return best
	}
	return ""
}
