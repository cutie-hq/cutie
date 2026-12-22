package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

// People on tickets (T-128): reporter, me, and assignees checked against
// the member set in the writer.

func addMembers(t *testing.T, tn *Tenant, ps ...string) {
	t.Helper()
	must(do(t, tn, admin, func(tx *Tx) (bool, error) {
		for _, p := range ps {
			tx.AddMember(p)
		}
		return true, nil
	}))
}

func view(t *testing.T, tn *Tenant, id string, f Fields) View {
	t.Helper()
	var v View
	_ = tn.Read(func(s *State) error { v, _ = s.Get(n(id), f); return nil })
	return v
}

func TestReporterAndReplay(t *testing.T) {
	tn, p, _ := newTenant(t)
	id := create(t, tn, CreateInput{Title: "a"})
	byBob := must(do(t, tn, bob, func(tx *Tx) (*WriteResult, error) { return tx.Create(&CreateInput{Title: "b"}) })).ID
	if v := view(t, tn, id, DefaultFields); v.Reporter != "" {
		t.Fatalf("reporter is in the default view: %+v", v)
	}
	if v := view(t, tn, id, DefaultFields|FReporter); v.Reporter != "alice" {
		t.Fatalf("reporter = %q, want alice", v.Reporter)
	}
	if v := view(t, tn, byBob, AllFields); v.Reporter != "bob" {
		t.Fatalf("all fields reporter = %q, want bob", v.Reporter)
	}
	f, err := ParseFields("+reporter", AllFields)
	if err != nil || f&FReporter == 0 {
		t.Fatalf("+reporter: %v %v", f, err)
	}
	// Reporter is never in a payload: replay takes it from the actor.
	rp := NewReplayer()
	for _, b := range p.batches {
		for _, e := range b.Events {
			if strings.Contains(string(e.Payload), "reporter") {
				t.Fatalf("event payload carries reporter: %s", e.Payload)
			}
			if err := rp.Apply(e); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := rp.State().Ticket(n(byBob)).Reporter; got != "bob" {
		t.Fatalf("replayed reporter = %q", got)
	}
	// Query by reporter.
	var ids []string
	_ = tn.Read(func(s *State) error {
		r, _ := s.Run(&Query{Reporter: "bob"})
		for _, v := range r.Items {
			ids = append(ids, v.ID)
		}
		return nil
	})
	if len(ids) != 1 || ids[0] != byBob {
		t.Fatalf("reporter=bob matched %v", ids)
	}
}

func TestAssigneeMeAndUnassign(t *testing.T) {
	tn, _, _ := newTenant(t)
	addMembers(t, tn, "alice")
	id := create(t, tn, CreateInput{Title: "a", Assignee: "me"})
	if got := view(t, tn, id, DefaultFields).Assignee; got != "alice" {
		t.Fatalf("create me = %q", got)
	}
	for _, un := range []string{"-", "", "  "} {
		must(do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Update(n(id), &UpdateInput{Assignee: &un}) }))
		if got := view(t, tn, id, DefaultFields).Assignee; got != "" {
			t.Fatalf("unassign with %q left %q", un, got)
		}
		me := "me"
		must(do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Update(n(id), &UpdateInput{Assignee: &me}) }))
		if got := view(t, tn, id, DefaultFields).Assignee; got != "alice" {
			t.Fatalf("update me = %q", got)
		}
	}
	// A batch resolves me too.
	r := must(do(t, tn, alice, func(tx *Tx) (*BatchResult, error) {
		return tx.Batch([]BatchOp{{Op: "create", Create: &CreateInput{Title: "b", Assignee: "me"}}})
	}))
	if got := view(t, tn, r.Results[0].(*WriteResult).ID, DefaultFields).Assignee; got != "alice" {
		t.Fatalf("batch me = %q", got)
	}
}

func TestAssigneeMustBeMember(t *testing.T) {
	tn, p, _ := newTenant(t)
	addMembers(t, tn, "alice", "brendan", "ann")
	assign := func(id, who string) error {
		_, err := do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Update(n(id), &UpdateInput{Assignee: &who}) })
		return err
	}
	id := create(t, tn, CreateInput{Title: "a"})

	// A typo: refused with a near match.
	err := assign(id, "brendon")
	me, _ := err.(*model.Error)
	if me == nil || me.Code != model.CodeUnknownAssignee || me.Message != `no member named "brendon" in this workspace` ||
		!strings.HasPrefix(me.Hint, "did you mean brendan?") || me.Extra["assignee"] != "brendon" {
		t.Fatalf("typo: %#v", err)
	}
	// A prefix suggests too; nothing close suggests nothing.
	if err := assign(id, "bren"); !strings.Contains(err.(*model.Error).Hint, "did you mean brendan?") {
		t.Fatalf("prefix hint: %v", err.(*model.Error).Hint)
	}
	if err := assign(id, "zzzzzzzz"); strings.Contains(err.(*model.Error).Hint, "did you mean") {
		t.Fatalf("far hint: %v", err.(*model.Error).Hint)
	}
	// Longer than any principal: refused before the near-match search
	// (quadratic in the name) and without echoing it.
	if err := assign(id, strings.Repeat("b", 1<<20)); code(err) != model.CodeInvalid || len(err.Error()) > 200 {
		t.Fatalf("over-long assignee: %.200v", err)
	}
	// Create refuses too.
	if _, err := do(t, tn, alice, func(tx *Tx) (*WriteResult, error) {
		return tx.Create(&CreateInput{Title: "x", Assignee: "nobody"})
	}); code(err) != model.CodeUnknownAssignee {
		t.Fatalf("create with a non-member: %v", err)
	}
	// A batch fails as a whole.
	before := len(p.batches)
	if _, err := do(t, tn, alice, func(tx *Tx) (*BatchResult, error) {
		return tx.Batch([]BatchOp{
			{Op: "create", Create: &CreateInput{Title: "ok", Assignee: "ann"}},
			{Op: "create", Create: &CreateInput{Title: "bad", Assignee: "anne"}},
		})
	}); code(err) != model.CodeUnknownAssignee {
		t.Fatalf("batch: %v", err)
	}
	if len(p.batches) != before {
		t.Fatal("a refused batch committed")
	}

	// A former member: refused, and said so.
	must0(t, assign(id, "ann"))
	must(do(t, tn, admin, func(tx *Tx) (*RemoveResult, error) { return tx.RemoveMember("ann", "") }))
	if err := assign(id, "ann"); code(err) != model.CodeUnknownAssignee || !strings.Contains(err.Error(), "ann is no longer a member") {
		t.Fatalf("former member: %v", err)
	}
	// claim_next's assignee is a filter, not an assignment.
	if r, err := do(t, tn, alice, func(tx *Tx) (*ClaimResult, error) {
		return tx.Claim(&ClaimInput{Assignee: "nobody"})
	}); (err != nil && code(err) != model.CodeNoWork) || (r != nil && r.Ticket != nil) {
		t.Fatalf("claim_next filter by a non-member: %+v %v", r, err)
	}
}

// A ticket whose assignee isn't a member (assigned before the rule, or by
// an event this branch never checks) keeps it through writes that don't
// change it, including re-sending the same assignee.
func TestLegacyAssigneeKept(t *testing.T) {
	st := projectState("T")
	tx := newTx(st, alice, time.Now())
	r := must(tx.Create(&CreateInput{Title: "old"}))
	old := st.Ticket(n(r.ID)).Clone()
	old.Assignee = "legacy"
	st.replace(st.Ticket(n(r.ID)), old)
	st.members["alice"] = true

	title, same := "renamed", "legacy"
	if _, err := newTx(st, alice, time.Now()).Update(n(r.ID), &UpdateInput{Title: &title, Assignee: &same}); err != nil {
		t.Fatalf("untouched legacy assignee refused: %v", err)
	}
	if got := st.Ticket(n(r.ID)).Assignee; got != "legacy" {
		t.Fatalf("assignee = %q", got)
	}
	other := "someone-else"
	if _, err := newTx(st, alice, time.Now()).Update(n(r.ID), &UpdateInput{Assignee: &other}); code(err) != model.CodeUnknownAssignee {
		t.Fatalf("changing to a non-member: %v", err)
	}
}

// Replay never checks; it counts violations for `qt admin verify`, but
// only after the workspace's first member.* event.
func TestReplayAssigneeIntegrity(t *testing.T) {
	ev := func(seq uint64, typ, id, data string) model.Event {
		return model.Event{Seq: seq, Actor: "root", Type: typ, ID: id, Payload: []byte(data)}
	}
	rp := NewReplayer()
	// Seq 1 creates project T; a pre-membership assignee is grandfathered.
	tn, p, _ := newTenant(t)
	_ = tn
	for _, e := range p.batches[0].Events {
		must0(t, rp.Apply(e))
	}
	seq := rp.State().seq
	steps := []model.Event{
		ev(seq+1, model.EvTicketCreated, "T-1", `{"title":"a","status_id":2,"priority":2,"version":1,"assignee":"old-name"}`),
		ev(seq+2, model.EvMemberAdded, "", `{"principal":"ann"}`),
		ev(seq+3, model.EvTicketUpdated, "T-1", `{"assignee":"ann","version":2}`),
		ev(seq+4, model.EvTicketUpdated, "T-1", `{"assignee":"","version":3}`),
		ev(seq+5, model.EvTicketUpdated, "T-1", `{"assignee":"ghost","version":4}`),
	}
	for _, e := range steps {
		must0(t, rp.Apply(e))
	}
	if rp.AssigneeViolations != 1 || len(rp.FirstViolations) != 1 || !strings.Contains(rp.FirstViolations[0], `"ghost"`) {
		t.Fatalf("violations = %d %v", rp.AssigneeViolations, rp.FirstViolations)
	}
	if got := rp.State().Ticket(1).Assignee; got != "ghost" {
		t.Fatalf("replay re-checked: assignee %q", got)
	}
}

// An assignee filter takes a comma list (T-163): "me,-" is mine or
// unassigned, never someone else's, on query and claim alike.
func TestAssigneeList(t *testing.T) {
	tn, _, _ := newTenant(t)
	addMembers(t, tn, "alice", "bob")
	bobs := create(t, tn, CreateInput{Title: "bob's", Assignee: "bob"}) // oldest: claimed first if unfiltered
	mine := create(t, tn, CreateInput{Title: "mine", Assignee: "me"})
	free := create(t, tn, CreateInput{Title: "free"})

	var ids []string
	_ = tn.Read(func(s *State) error {
		r, err := s.Run(&Query{Assignee: ResolveMe(" me , -", "alice")})
		must0(t, err)
		for _, v := range r.Items {
			ids = append(ids, v.ID)
		}
		return nil
	})
	if strings.Join(ids, ",") != mine+","+free {
		t.Fatalf("query me,- = %v, want [%s %s]", ids, mine, free)
	}

	for _, want := range []string{mine, free} {
		if v := claim(t, tn, alice, ClaimInput{Assignee: "me,-"}); v == nil || v.ID != want {
			t.Fatalf("claim me,- = %+v, want %s", v, want)
		}
	}
	if v := claim(t, tn, alice, ClaimInput{Assignee: "me,-"}); v != nil {
		t.Fatalf("claim me,- took %s, assigned to bob", v.ID)
	}
	if v := claim(t, tn, alice, ClaimInput{Assignee: "bob,-"}); v == nil || v.ID != bobs {
		t.Fatalf("claim bob,- = %+v, want %s", v, bobs)
	}
}
