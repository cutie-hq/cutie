package engine

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/cutie-hq/cutie/internal/model"
)

func members(tn *Tenant, all bool) []Member {
	var out []Member
	_ = tn.Read(func(s *State) error { out = s.Members(all); return nil })
	return out
}

// Adding is idempotent; removal makes a former member, who can be re-added.
// Neither touches any ticket's version.
func TestMemberAddRemoveReadd(t *testing.T) {
	tn, p, _ := newTenant(t)
	id := create(t, tn, CreateInput{Title: "a"})
	add := func(name string) bool {
		return must(do(t, tn, admin, func(tx *Tx) (bool, error) { return tx.AddMember(name), nil }))
	}
	if !add("ann") || add("ann") {
		t.Fatal("first add should add, second be a no-op")
	}
	events := 0
	for _, b := range p.batches {
		for _, e := range b.Events {
			if e.Type == model.EvMemberAdded {
				events++
			}
		}
	}
	if events != 1 {
		t.Fatalf("member.added events = %d, want 1", events)
	}
	rm := must(do(t, tn, admin, func(tx *Tx) (*RemoveResult, error) { return tx.RemoveMember("ann", "") }))
	if !rm.Removed {
		t.Fatal("remove of a member reported nothing removed")
	}
	if again := must(do(t, tn, admin, func(tx *Tx) (*RemoveResult, error) { return tx.RemoveMember("ann", "") })); again.Removed {
		t.Fatal("second remove should be a no-op")
	}
	if got := members(tn, true); !slices.Equal(got, []Member{{"ann", false}}) {
		t.Fatalf("members(all) = %+v", got)
	}
	if got := members(tn, false); len(got) != 0 {
		t.Fatalf("current members = %+v", got)
	}
	var m Membership
	_ = tn.Read(func(s *State) error { m = s.Membership("ann"); return nil })
	if m != FormerMember {
		t.Fatalf("membership = %v, want former", m)
	}
	if !add("ann") {
		t.Fatal("re-adding a former member should add")
	}
	_ = tn.Read(func(s *State) error {
		if v := s.Ticket(n(id)).Version; v != 1 {
			t.Errorf("ticket version = %d; member events must not bump it", v)
		}
		return nil
	})
}

// Removal unassigns open tickets (todo/active) and releases the member's
// leases in the same commit; done and cancelled tickets keep the assignee.
// The whole log replays to the live state.
func TestRemoveMemberUnassignsAndReleases(t *testing.T) {
	tn, p, _ := newTenant(t)
	ann := model.Actor{Workspace: "w", Name: "ann", Scope: model.ScopeWrite}
	must(do(t, tn, admin, func(tx *Tx) (bool, error) { tx.AddMember("bob"); return tx.AddMember("ann"), nil }))
	p0, p1 := 0, 1
	todo := create(t, tn, CreateInput{Title: "todo", Assignee: "ann", Priority: &p1})
	active := create(t, tn, CreateInput{Title: "active", Assignee: "ann", Status: "in_progress"})
	done := create(t, tn, CreateInput{Title: "done", Assignee: "ann", Status: "done"})
	gone := create(t, tn, CreateInput{Title: "cancelled", Assignee: "ann", Status: "cancelled"})
	other := create(t, tn, CreateInput{Title: "bob's", Assignee: "bob"})
	leased := create(t, tn, CreateInput{Title: "leased, unassigned", Priority: &p0})
	claim(t, tn, ann, ClaimInput{}) // the most urgent ready ticket: leased (P0)
	claim(t, tn, ann, ClaimInput{}) // then todo (P1)

	before := len(p.batches)
	res := must(do(t, tn, admin, func(tx *Tx) (*RemoveResult, error) { return tx.RemoveMember("ann", "") }))
	if len(p.batches) != before+1 {
		t.Fatalf("removal took %d commits, want 1", len(p.batches)-before)
	}
	if !slices.Equal(res.Unassigned, []string{todo, active}) {
		t.Fatalf("unassigned = %v, want [%s %s]", res.Unassigned, todo, active)
	}
	if !slices.Equal(res.Released, []string{todo, leased}) {
		t.Fatalf("released = %v, want [%s %s]", res.Released, todo, leased)
	}
	_ = tn.Read(func(s *State) error {
		for id, want := range map[string]string{todo: "", active: "", done: "ann", gone: "ann", other: "bob", leased: ""} {
			if got := s.Ticket(n(id)).Assignee; got != want {
				t.Errorf("%s assignee = %q, want %q", id, got, want)
			}
		}
		if len(s.leases) != 0 {
			t.Errorf("leases left: %v", s.leases)
		}
		return nil
	})
	// member.removed comes first; the unassignments are ordinary updates.
	evs := p.batches[len(p.batches)-1].Events
	if evs[0].Type != model.EvMemberRemoved || string(evs[0].Payload) != `{"principal":"ann"}` {
		t.Fatalf("first event = %s %s", evs[0].Type, evs[0].Payload)
	}

	rp := NewReplayer()
	for _, b := range p.batches {
		for _, e := range b.Events {
			must0(t, rp.Apply(e))
		}
	}
	got, _ := json.Marshal(rp.State().Snapshot())
	if want := snapshotJSON(t, tn); string(got) != want {
		t.Fatalf("replay differs:\nlive     %s\nreplayed %s", want, got)
	}
}

// Removal with a target hands the open tickets to that member instead of
// unassigning them; leases are still released and closed tickets keep
// their assignee. A bad target is refused with nothing written.
func TestRemoveMemberTransfers(t *testing.T) {
	tn, p, _ := newTenant(t)
	ann := model.Actor{Workspace: "w", Name: "ann", Scope: model.ScopeWrite}
	must(do(t, tn, admin, func(tx *Tx) (bool, error) { tx.AddMember("bob"); tx.AddMember("cal"); return tx.AddMember("ann"), nil }))
	must(do(t, tn, admin, func(tx *Tx) (*RemoveResult, error) { return tx.RemoveMember("cal", "") }))
	todo := create(t, tn, CreateInput{Title: "todo", Assignee: "ann"})
	active := create(t, tn, CreateInput{Title: "active", Assignee: "ann", Status: "in_progress"})
	done := create(t, tn, CreateInput{Title: "done", Assignee: "ann", Status: "done"})
	claim(t, tn, ann, ClaimInput{}) // todo

	before := len(p.batches)
	for _, bad := range []string{"ann", "cal", "nobody"} {
		_, err := do(t, tn, admin, func(tx *Tx) (*RemoveResult, error) { return tx.RemoveMember("ann", bad) })
		if code(err) != model.CodeUnknownAssignee {
			t.Fatalf("transfer to %q: %v, want unknown_assignee", bad, err)
		}
	}
	if len(p.batches) != before || members(tn, false)[0] != (Member{"ann", true}) {
		t.Fatal("a refused transfer changed something")
	}

	res := must(do(t, tn, admin, func(tx *Tx) (*RemoveResult, error) { return tx.RemoveMember("ann", "bob") }))
	if !slices.Equal(res.Transferred, []string{todo, active}) || len(res.Unassigned) != 0 {
		t.Fatalf("transferred = %v, unassigned = %v; want [%s %s] and none", res.Transferred, res.Unassigned, todo, active)
	}
	if !slices.Equal(res.Released, []string{todo}) {
		t.Fatalf("released = %v, want [%s]", res.Released, todo)
	}
	_ = tn.Read(func(s *State) error {
		for id, want := range map[string]string{todo: "bob", active: "bob", done: "ann"} {
			if got := s.Ticket(n(id)).Assignee; got != want {
				t.Errorf("%s assignee = %q, want %q", id, got, want)
			}
		}
		if len(s.leases) != 0 {
			t.Errorf("leases left: %v", s.leases)
		}
		return nil
	})

	rp := NewReplayer()
	for _, b := range p.batches {
		for _, e := range b.Events {
			must0(t, rp.Apply(e))
		}
	}
	got, _ := json.Marshal(rp.State().Snapshot())
	if want := snapshotJSON(t, tn); string(got) != want {
		t.Fatalf("replay differs:\nlive     %s\nreplayed %s", want, got)
	}
}

// A command that fails after adding a member leaves no trace of the add.
func TestMemberAddRollsBack(t *testing.T) {
	tn, _, _ := newTenant(t)
	_, err := tn.Do(t.Context(), admin, "", func(tx *Tx) (any, error) {
		tx.AddMember("ann")
		return nil, errors.New("later step failed")
	})
	if err == nil {
		t.Fatal("expected the command to fail")
	}
	if got := members(tn, true); len(got) != 0 {
		t.Fatalf("members after rollback = %+v", got)
	}
}

func TestMemberEventNeedsPrincipal(t *testing.T) {
	err := NewReplayer().Apply(model.Event{Seq: 1, Type: model.EvMemberAdded, Payload: json.RawMessage(`{}`)})
	if err == nil {
		t.Fatal("member.added without a principal should not replay")
	}
}
