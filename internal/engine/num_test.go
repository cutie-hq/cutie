package engine

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

// An explicit create num (admin only, for imports that keep their source's
// numbers) is at least the project's next, leaves a gap, and moves the next
// past it; replay reproduces the numbering (T-238).
func TestCreateNum(t *testing.T) {
	tn, p, _ := newTenant(t)
	num := func(v uint32) *uint32 { return &v }
	mk := func(a model.Actor, in CreateInput) (*WriteResult, error) {
		return do(t, tn, a, func(tx *Tx) (*WriteResult, error) { return tx.Create(&in) })
	}
	if _, err := mk(alice, CreateInput{Title: "x", Num: num(5)}); code(err) != model.CodeForbidden {
		t.Fatalf("write scope: %v", err)
	}
	if r := must(mk(admin, CreateInput{Title: "first", Num: num(1)})); r.ID != "T-1" {
		t.Fatalf("the next itself: %s", r.ID)
	}
	if r := must(mk(admin, CreateInput{Title: "gap", Num: num(7)})); r.ID != "T-7" {
		t.Fatalf("after a gap: %s", r.ID)
	}
	for _, v := range []uint32{1, 6} { // taken, and a skipped number below the next
		if _, err := mk(admin, CreateInput{Title: "x", Num: num(v)}); code(err) != model.CodeInvalid {
			t.Fatalf("num %d below the next: %v", v, err)
		}
	}
	if _, err := mk(admin, CreateInput{Title: "x", Num: num(MaxNum + 1)}); code(err) != model.CodeInvalid {
		t.Fatalf("num over the cap: %v", err)
	}
	if r := must(mk(alice, CreateInput{Title: "plain"})); r.ID != "T-8" {
		t.Fatalf("plain create after num 7: %s", r.ID)
	}
	// In a batch, a later op names the explicit number by its id.
	b := must(do(t, tn, admin, func(tx *Tx) (*BatchResult, error) {
		return tx.Batch([]BatchOp{
			{Op: "create", Create: &CreateInput{Title: "dep", Num: num(20)}},
			{Op: "create", Create: &CreateInput{Title: "child", Num: num(21), Parent: "T-20", DependsOn: []string{"T-20"}}},
		})
	}))
	if b.Results[1].(*WriteResult).ID != "T-21" {
		t.Fatalf("batch: %+v", b.Results)
	}

	rp := NewReplayer()
	for _, b := range p.batches {
		for _, e := range b.Events {
			if err := rp.Apply(e); err != nil {
				t.Fatal(err)
			}
		}
	}
	replayed, _ := json.Marshal(rp.State().Snapshot())
	if live := snapshotJSON(t, tn); string(replayed) != live {
		t.Fatalf("replay differs:\nlive     %s\nreplayed %s", live, replayed)
	}
	if id := must(do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Create(&CreateInput{Title: "next"}) })).ID; id != "T-22" {
		t.Fatalf("next after the batch: %s", id)
	}
}

// An import keeps who wrote a ticket or comment and when (admin only). The
// event's actor stays the importer; the payload carries the original only
// where it differs, and replay uses it (T-238).
func TestCreateAttribution(t *testing.T) {
	tn, p, c := newTenant(t)
	then := time.Date(2025, 3, 1, 9, 30, 0, 0, time.UTC)
	future := c.now().Add(time.Hour)
	ancient := time.Date(1500, 3, 1, 0, 0, 0, 0, time.UTC) // the store's Unix nanoseconds can't hold it
	mk := func(a model.Actor, in CreateInput) (*WriteResult, error) {
		return do(t, tn, a, func(tx *Tx) (*WriteResult, error) { return tx.Create(&in) })
	}
	cm := func(a model.Actor, id, outcome, who string, at *time.Time) (*CommentResult, error) {
		return do(t, tn, a, func(tx *Tx) (*CommentResult, error) { return tx.CommentAs(n(id), "hi", outcome, who, at) })
	}
	for _, in := range []CreateInput{{Title: "x", Reporter: "anna"}, {Title: "x", CreatedAt: &then}} {
		if _, err := mk(alice, in); code(err) != model.CodeForbidden {
			t.Fatalf("write scope %+v: %v", in, err)
		}
	}
	for _, in := range []CreateInput{{Title: "x", Reporter: "me"}, {Title: "x", Reporter: "a\nb"}, {Title: "x", CreatedAt: &future}, {Title: "x", CreatedAt: &ancient}} {
		if _, err := mk(admin, in); code(err) != model.CodeInvalid {
			t.Fatalf("bad attribution %+v: %v", in, err)
		}
	}
	// Ex-colleagues and agents need not be members.
	id := must(mk(admin, CreateInput{Title: "old", Reporter: "Anna K.", CreatedAt: &then})).ID
	plain := must(mk(admin, CreateInput{Title: "plain", Reporter: "root"})).ID // the actor: no payload key
	if _, err := cm(alice, id, "", "anna", nil); code(err) != model.CodeForbidden {
		t.Fatalf("comment write scope: %v", err)
	}
	if _, err := cm(admin, id, "passed", "anna", nil); code(err) != model.CodeInvalid {
		t.Fatalf("imported outcome: %v", err)
	}
	must(cm(admin, id, "", "anna", &then))
	must(cm(admin, id, "", "", nil))

	var tk *model.Ticket
	_ = tn.Read(func(s *State) error { tk = s.ticket(n(id)); return nil })
	if tk.Reporter != "Anna K." || !tk.CreatedAt.Equal(then) || tk.UpdatedAt.Equal(then) {
		t.Fatalf("ticket %+v", tk)
	}
	var created, plainCreated, comments []model.Event
	for _, b := range p.batches {
		for _, e := range b.Events {
			switch {
			case e.Type == model.EvTicketCreated && e.ID == id:
				created = append(created, e)
			case e.Type == model.EvTicketCreated && e.ID == plain:
				plainCreated = append(plainCreated, e)
			case e.Type == model.EvCommentAdded:
				comments = append(comments, e)
			}
		}
	}
	if e := created[0]; e.Actor != "root" || !strings.Contains(string(e.Payload), `"reporter":"Anna K."`) || !strings.Contains(string(e.Payload), `"created_at":"2025-03-01T09:30:00Z"`) {
		t.Fatalf("ticket.created %s %s", e.Actor, e.Payload)
	}
	if pl := string(plainCreated[0].Payload); strings.Contains(pl, "reporter") || strings.Contains(pl, "created_at") {
		t.Fatalf("an ordinary create carries attribution: %s", pl)
	}
	if len(comments) != 2 || comments[0].Actor != "root" || string(comments[0].Payload) != `{"author":"anna","body":"hi","comment":1,"created_at":"2025-03-01T09:30:00Z"}` ||
		string(comments[1].Payload) != `{"body":"hi","comment":2}` {
		t.Fatalf("comment.added %+v", comments)
	}

	rp := NewReplayer()
	for _, b := range p.batches {
		for _, e := range b.Events {
			if err := rp.Apply(e); err != nil {
				t.Fatal(err)
			}
		}
	}
	replayed, _ := json.Marshal(rp.State().Snapshot())
	if live := snapshotJSON(t, tn); string(replayed) != live {
		t.Fatalf("replay differs:\nlive     %s\nreplayed %s", live, replayed)
	}
	var live []model.Comment
	for _, b := range p.batches {
		live = append(live, b.Comments...)
	}
	lj, _ := json.Marshal(live)
	rj, _ := json.Marshal(rp.Comments)
	if string(lj) != string(rj) || rp.Comments[0].Author != "anna" || !rp.Comments[0].CreatedAt.Equal(then) || rp.Comments[1].Author != "root" {
		t.Fatalf("replayed comments:\nlive     %s\nreplayed %s", lj, rj)
	}
}
