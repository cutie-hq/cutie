package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

// newProjects is a tenant with the given projects and no default.
func newProjects(t *testing.T, prefixes ...string) (*Tenant, *memPersist) {
	t.Helper()
	p := &memPersist{}
	c := &clock{t: time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)}
	tn := Open("w", NewState(NewSnapshot()), p, Options{Now: c.now})
	t.Cleanup(tn.Close)
	for _, pr := range prefixes {
		addProject(t, tn, pr)
	}
	return tn, p
}

func resolve(t *testing.T, tn *Tenant, id string) uint32 {
	t.Helper()
	var n uint32
	if err := tn.Read(func(s *State) error {
		var err error
		n, err = s.Resolve(id)
		return err
	}); err != nil {
		t.Fatalf("resolve %s: %v", id, err)
	}
	return n
}

func delProject(tn *Tenant, prefix string) error {
	_, err := tn.Do(context.Background(), admin, "", func(tx *Tx) (any, error) { return nil, tx.DeleteProject(prefix) })
	return err
}

func hint(err error) string {
	if me, ok := err.(*model.Error); ok {
		return me.Hint
	}
	return ""
}

// Each project numbers its tickets independently, and an id reads back on
// either project.
func TestProjectsAllocateIndependently(t *testing.T) {
	tn, _ := newProjects(t, "AUTH", "OPS")
	got := []string{
		create(t, tn, CreateInput{Project: "AUTH", Title: "a"}),
		create(t, tn, CreateInput{Project: "ops", Title: "b"}),
		create(t, tn, CreateInput{Project: "AUTH", Title: "c"}),
		create(t, tn, CreateInput{Project: " Ops ", Title: "d"}),
	}
	if strings.Join(got, " ") != "AUTH-1 OPS-1 AUTH-2 OPS-2" {
		t.Fatalf("ids = %v", got)
	}
	for _, id := range got {
		if err := tn.Read(func(s *State) error {
			n, err := s.Resolve(strings.ToLower(id))
			if err != nil {
				return err
			}
			v, err := s.Get(n, DefaultFields)
			if err == nil && v.ID != id {
				t.Errorf("get %s = %s", id, v.ID)
			}
			return err
		}); err != nil {
			t.Fatalf("get %s: %v", id, err)
		}
	}
	// Distinct projects never alias: OPS-3 was never issued.
	if err := tn.Read(func(s *State) error { _, err := s.Resolve("OPS-3"); return err }); code(err) != model.CodeNotFound {
		t.Fatalf("OPS-3 = %v, want not_found", err)
	}
}

// A dependency on another project's ticket blocks claim_next until it is
// done, like any other edge.
func TestCrossProjectDependencyBlocksClaim(t *testing.T) {
	tn, _ := newProjects(t, "AUTH", "OPS")
	a := create(t, tn, CreateInput{Project: "AUTH", Title: "token store"})
	o := create(t, tn, CreateInput{Project: "OPS", Title: "deploy", DependsOn: []string{a}})
	if v := claim(t, tn, alice, ClaimInput{Project: "OPS"}); v != nil {
		t.Fatalf("claimed %s while %s is open", v.ID, a)
	}
	if v := claim(t, tn, alice, ClaimInput{}); v == nil || v.ID != a {
		t.Fatalf("claim = %+v, want %s", v, a)
	}
	an := resolve(t, tn, a)
	res := must(do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Complete(an, nil) }))
	if len(res.Unblocked) != 1 || res.Unblocked[0] != o {
		t.Fatalf("unblocked = %v, want [%s]", res.Unblocked, o)
	}
	if v := claim(t, tn, bob, ClaimInput{Project: "OPS"}); v == nil || v.ID != o || len(v.DependsOn) != 1 || v.DependsOn[0] != a {
		t.Fatalf("claim = %+v, want %s depending on %s", v, o, a)
	}
}

// The project filter narrows claim_next and queries (ready included).
func TestProjectFilter(t *testing.T) {
	tn, _ := newProjects(t, "AUTH", "OPS")
	create(t, tn, CreateInput{Project: "AUTH", Title: "a", Priority: new(int)})
	o := create(t, tn, CreateInput{Project: "OPS", Title: "b"})
	if v := claim(t, tn, alice, ClaimInput{Project: "ops"}); v == nil || v.ID != o {
		t.Fatalf("claim in OPS = %+v, want %s", v, o)
	}
	yes := true
	var ready, all *QueryResult
	_ = tn.Read(func(s *State) error {
		ready, _ = s.Run(&Query{Project: "AUTH", Ready: &yes})
		all, _ = s.Run(&Query{Project: "OPS"})
		return nil
	})
	if ready.Total != 1 || ready.Items[0].ID != "AUTH-1" || all.Total != 1 || all.Items[0].ID != o {
		t.Fatalf("ready in AUTH = %+v; OPS = %+v", ready, all)
	}
	err := tn.Read(func(s *State) error { _, err := s.Run(&Query{Project: "NOPE"}); return err })
	if code(err) != model.CodeInvalid || !strings.Contains(hint(err), "AUTH, OPS") {
		t.Fatalf("unknown project = %v (%s)", err, hint(err))
	}
	_, err = do(t, tn, alice, func(tx *Tx) (*ClaimResult, error) { return tx.Claim(&ClaimInput{Project: "NOPE"}) })
	if code(err) != model.CodeInvalid {
		t.Fatalf("claim in unknown project = %v", err)
	}
}

// With no projects every create is refused with how to make one; with one,
// project is optional; with several it must be named (batch creates too).
func TestCreateNeedsAProject(t *testing.T) {
	tn, _ := newProjects(t)
	_, err := do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Create(&CreateInput{Title: "x"}) })
	if code(err) != model.CodeInvalid || hint(err) != NoProjectsHint {
		t.Fatalf("no projects: %v (%s)", err, hint(err))
	}
	addProject(t, tn, "AUTH")
	if id := create(t, tn, CreateInput{Title: "x"}); id != "AUTH-1" {
		t.Fatalf("only project: %s", id)
	}
	addProject(t, tn, "OPS")
	_, err = do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Create(&CreateInput{Title: "y"}) })
	if code(err) != model.CodeInvalid || hint(err) != "projects: AUTH, OPS" {
		t.Fatalf("several projects: %v (%s)", err, hint(err))
	}
	// No inheritance from the parent: a batch child must name its project.
	var ops []BatchOp
	must0(t, json.Unmarshal([]byte(`[{"op":"create","ref":"$e","project":"OPS","title":"epic"},
		{"op":"create","parent":"$e","title":"child"}]`), &ops))
	_, err = do(t, tn, alice, func(tx *Tx) (*BatchResult, error) { return tx.Batch(ops) })
	if code(err) != model.CodeInvalid {
		t.Fatalf("batch child without project: %v", err)
	}
	// The failed batch rolled back OPS's counter.
	if id := create(t, tn, CreateInput{Project: "OPS", Title: "z"}); id != "OPS-1" {
		t.Fatalf("after rollback: %s, want OPS-1", id)
	}
	_, err = do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Create(&CreateInput{Project: "WEB", Title: "w"}) })
	if code(err) != model.CodeInvalid {
		t.Fatalf("unknown project: %v", err)
	}
}

// A bare number names a ticket only while the workspace has one project.
func TestBareIDs(t *testing.T) {
	tn, _ := newProjects(t, "AUTH")
	create(t, tn, CreateInput{Title: "a"})
	if n := resolve(t, tn, "1"); n != 1 {
		t.Fatalf("bare 1 = %d", n)
	}
	addProject(t, tn, "OPS")
	err := tn.Read(func(s *State) error { _, err := s.Resolve("1"); return err })
	if code(err) != model.CodeInvalid || hint(err) != "projects: AUTH, OPS" {
		t.Fatalf("ambiguous bare id: %v (%s)", err, hint(err))
	}
	for _, bad := range []string{"AUTH-", "-1", "AU TH-1", "1A-1", "AUTH-0", "AUTH-x"} {
		err := tn.Read(func(s *State) error { _, err := s.Resolve(bad); return err })
		if code(err) != model.CodeInvalid {
			t.Errorf("%q: %v", bad, err)
		}
	}
	err = tn.Read(func(s *State) error { _, err := s.Resolve("WEB-1"); return err })
	if code(err) != model.CodeNotFound {
		t.Fatalf("unknown prefix: %v", err)
	}
}

// Prefixes are validated and unique; a prefix is fixed once it has issued
// an id; only an unused project that isn't the last can be deleted.
func TestProjectRules(t *testing.T) {
	tn, _ := newProjects(t)
	mk := func(prefix, name string) error {
		_, err := do(t, tn, admin, func(tx *Tx) (*ProjectView, error) {
			return tx.CreateProject(&ProjectInput{Prefix: prefix, Name: name})
		})
		return err
	}
	for _, bad := range [][2]string{{"", "x"}, {"1AB", "x"}, {"A-B", "x"}, {"ABCDEFGHIJK", "x"}, {"OK", " "}, {"OK", strings.Repeat("n", 65)},
		{"OK", "a\nb"}, {"OK", "a\rb"}, {"OK", "a\tb"}, {"OK", "a\u2028b"}, {"OK", "a\u2029b"}, {"OK", "a\x00b"}, {"OK", "a\u0085b"},
		{"OK", "a\U000E0041b"}, {"OK", "a\u202eb"}, {"OK", "a\u200bb"},
		{"OK", "\u200c\u200d"}, {"OK", " \u200d \u200c\u3000\u200d "}} {
		if code(mk(bad[0], bad[1])) != model.CodeInvalid {
			t.Errorf("created %q %q", bad[0], bad[1])
		}
	}
	v := must(do(t, tn, admin, func(tx *Tx) (*ProjectView, error) {
		return tx.CreateProject(&ProjectInput{Prefix: " auth ", Name: " Auth service "})
	}))
	if *v != (ProjectView{ID: 1, Prefix: "AUTH", Name: "Auth service"}) {
		t.Fatalf("created %+v", v)
	}
	if code(mk("Auth", "again")) != model.CodeInvalid {
		t.Fatal("duplicate prefix accepted")
	}
	must0(t, mk("OPS", "Ops"))
	must0(t, mk("INTL", "Équipe 🚀 👩\u200d💻"))
	must0(t, mk("DEV", "👩\u200d💻"))
	upd := func(prefix string, p ProjectPatch) (*ProjectView, error) {
		return do(t, tn, admin, func(tx *Tx) (*ProjectView, error) { return tx.UpdateProject(prefix, &p) })
	}
	del := func(prefix string) error { return delProject(tn, prefix) }
	sec, ops := "SEC", "OPS"
	if v, err := upd("auth", ProjectPatch{Prefix: &sec}); err != nil || v.Prefix != "SEC" || v.ID != 1 {
		t.Fatalf("rename unused prefix: %+v %v", v, err)
	}
	if _, err := upd("SEC", ProjectPatch{Prefix: &ops}); code(err) != model.CodeInvalid {
		t.Fatalf("rename onto a taken prefix: %v", err)
	}
	create(t, tn, CreateInput{Project: "SEC", Title: "x"})
	auth := "AUTH"
	if _, err := upd("SEC", ProjectPatch{Prefix: &auth}); code(err) != model.CodeInvalid {
		t.Fatalf("rename issued prefix: %v", err)
	}
	name := "Security"
	if v, err := upd("SEC", ProjectPatch{Name: &name}); err != nil || v.Name != "Security" {
		t.Fatalf("rename issued project's name: %+v %v", v, err)
	}
	multiLine := "x\ny"
	if _, err := upd("SEC", ProjectPatch{Name: &multiLine}); code(err) != model.CodeInvalid {
		t.Fatalf("rename to a multi-line name: %v", err)
	}
	if err := del("SEC"); code(err) != model.CodeInUse {
		t.Fatalf("delete issued project: %v", err)
	}
	must0(t, del("OPS"))
	if err := del("SEC"); code(err) != model.CodeInUse {
		t.Fatalf("delete issued last project: %v", err)
	}
	must0(t, mk("WEB", "Web"))
	if err := del("WEB"); err != nil {
		t.Fatalf("delete unused project: %v", err)
	}
	// Only the last project left, unused: still refused.
	tn2, _ := newProjects(t, "ONE")
	if err := delProject(tn2, "ONE"); code(err) != model.CodeInUse {
		t.Fatalf("delete the only project: %v", err)
	}
}

// The log reproduces state through the change feed's path (ids only, no
// internal numbers), and a ticket.created naming no project is refused.
func TestProjectReplay(t *testing.T) {
	tn, p := newProjects(t, "AUTH", "OPS", "TMP")
	a := create(t, tn, CreateInput{Project: "AUTH", Title: "a"})
	o := create(t, tn, CreateInput{Project: "OPS", Title: "o", DependsOn: []string{a}, Parent: a})
	on := resolve(t, tn, o)
	must(do(t, tn, alice, func(tx *Tx) (*CommentResult, error) { return tx.Comment(on, "hi") }))
	v := uint64(1)
	gone := resolve(t, tn, create(t, tn, CreateInput{Project: "OPS", Title: "gone"}))
	must(do(t, tn, admin, func(tx *Tx) (*DeleteResult, error) { return tx.Delete(gone, &v) }))
	name := "Temp"
	must(do(t, tn, admin, func(tx *Tx) (*ProjectView, error) { return tx.UpdateProject("TMP", &ProjectPatch{Name: &name}) }))
	must0(t, delProject(tn, "TMP"))
	claim(t, tn, alice, ClaimInput{Project: "AUTH"})

	want := snapshotJSON(t, tn)
	for _, feed := range []bool{false, true} {
		rp := NewReplayer()
		for _, b := range p.batches {
			for _, e := range b.Events {
				if feed {
					e.Ticket = 0 // the change feed carries ids only
				}
				must0(t, rp.Apply(e))
			}
		}
		got, _ := json.Marshal(rp.State().Snapshot())
		if string(got) != want {
			t.Fatalf("feed=%v replay:\n%s\nwant\n%s", feed, got, want)
		}
	}

	// Replay never makes a project: a ticket.created whose prefix names
	// none is an error, even in a log with no projects at all.
	err := NewReplayer().Apply(model.Event{Seq: 1, TS: time.Now().UTC(), Type: model.EvTicketCreated, ID: "T-1",
		Payload: json.RawMessage(`{"title":"a","status_id":2,"priority":2,"version":1}`)})
	if err == nil || !strings.Contains(err.Error(), "T-1 names no project") {
		t.Fatalf("ticket.created with no projects = %v", err)
	}
}

// Ticket ids in error messages and results carry their project's prefix.
func TestProjectIDsInResults(t *testing.T) {
	tn, _ := newProjects(t, "AUTH", "OPS")
	a := create(t, tn, CreateInput{Project: "AUTH", Title: "a"})
	o := create(t, tn, CreateInput{Project: "OPS", Title: "o", DependsOn: []string{a}})
	r := must(do(t, tn, alice, func(tx *Tx) (*ClaimIDsResult, error) {
		return tx.ClaimIDs(&ClaimIDsInput{IDs: []string{"ops-1", "AUTH-9"}})
	}))
	if r.Why["OPS-1"] != "blocked by AUTH-1" || r.Why["AUTH-9"] != "not found" || len(r.Tickets) != 0 {
		t.Fatalf("why = %v", r.Why)
	}
	an := resolve(t, tn, a)
	_, err := do(t, tn, alice, func(tx *Tx) (*WriteResult, error) {
		return tx.Update(an, &UpdateInput{AddDeps: []string{o}})
	})
	if code(err) != model.CodeCycle || !strings.Contains(err.Error(), "AUTH-1 → OPS-1 → AUTH-1") {
		t.Fatalf("cycle = %v", err)
	}
	_, err = tn.Do(context.Background(), alice, "", func(tx *Tx) (any, error) {
		return tx.ClaimIDs(&ClaimIDsInput{IDs: []string{"1"}})
	})
	if code(err) != model.CodeInvalid {
		t.Fatalf("bare id with two projects: %v", err)
	}
}
