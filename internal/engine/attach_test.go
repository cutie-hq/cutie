package engine

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

const testSum = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"

func attach(t *testing.T, tn *Tenant, a model.Actor, id, name string) (*AttachResult, error) {
	t.Helper()
	return do(t, tn, a, func(tx *Tx) (*AttachResult, error) {
		return tx.Attach(n(id), AttachInput{Name: name, ContentType: "text/plain", Size: 4, SHA256: testSum, Object: "o-" + a.Name})
	})
}

func attachments(t *testing.T, tn *Tenant, id string) []model.Attachment {
	t.Helper()
	var v View
	_ = tn.Read(func(s *State) error { v = must(s.Get(n(id), DefaultFields|FAttachments)); return nil })
	return v.Attachments
}

func TestAttachments(t *testing.T) {
	tn, p, _ := newTenant(t)
	x := create(t, tn, CreateInput{Title: "x"})

	a := must(attach(t, tn, alice, x, "log.txt"))
	b := must(attach(t, tn, bob, x, "log.txt")) // same name and bytes: a second attachment
	if a.ID != x || a.Attachment != 1 || b.Attachment != 2 {
		t.Fatalf("attach results %+v %+v", a, b)
	}
	got := attachments(t, tn, x)
	if len(got) != 2 || got[0].Author != "alice" || got[1].Author != "bob" || got[0].Name != "log.txt" || got[0].SHA256 != testSum {
		t.Fatalf("attachments %+v", got)
	}
	// Not in the default view, and no version bump.
	var v View
	_ = tn.Read(func(s *State) error { v = must(s.Get(n(x), DefaultFields)); return nil })
	if v.Attachments != nil || v.Version != 1 {
		t.Fatalf("default view %+v", v)
	}
	last := p.batches[len(p.batches)-1]
	if len(last.Attachments) != 1 || last.Attachments[0].N != n(x) || last.NextAttachmentID != 3 {
		t.Fatalf("batch %+v", last)
	}
	var payload map[string]any
	_ = json.Unmarshal(last.Events[0].Payload, &payload)
	if last.Events[0].Type != model.EvAttachmentAdded || payload["sha256"] != testSum || payload["object"] != "o-bob" || payload["name"] != "log.txt" {
		t.Fatalf("event %s %s", last.Events[0].Type, last.Events[0].Payload)
	}

	// Any write token removes any attachment; a read token can't.
	reader := model.Actor{Workspace: "w", Name: "r", Scope: model.ScopeRead}
	if _, err := do(t, tn, reader, func(tx *Tx) (*DeleteResult, error) { return tx.Detach(n(x), a.Attachment) }); code(err) != model.CodeForbidden {
		t.Fatalf("read detach: %v", err)
	}
	r := must(do(t, tn, bob, func(tx *Tx) (*DeleteResult, error) { return tx.Detach(n(x), a.Attachment) }))
	// It hands back the removed attachment's object to delete, never sent.
	if r.Attachment != a.Attachment || !r.Deleted || strings.Join(r.Objects, ",") != "o-alice" {
		t.Fatalf("detach %+v", r)
	}
	if b, _ := json.Marshal(r); strings.Contains(string(b), "o-alice") {
		t.Fatalf("objects on the wire: %s", b)
	}
	if got := attachments(t, tn, x); len(got) != 1 || got[0].ID != b.Attachment {
		t.Fatalf("after detach %+v", got)
	}
	if _, err := do(t, tn, bob, func(tx *Tx) (*DeleteResult, error) { return tx.Detach(n(x), a.Attachment) }); code(err) != model.CodeNotFound {
		t.Fatalf("detach twice: %v", err)
	}
	if rm := p.batches[len(p.batches)-1].RemovedAttachments; len(rm) != 1 || rm[0] != a.Attachment {
		t.Fatalf("removed %v", rm)
	}
	// Deleting the ticket hands back the objects of all its attachments.
	must(attach(t, tn, alice, x, "c.txt"))
	if d := must(del(t, tn, admin, x, ver(1))); strings.Join(d.Objects, ",") != "o-bob,o-alice" {
		t.Fatalf("ticket delete objects %v", d.Objects)
	}
}

func TestAttachLimits(t *testing.T) {
	tn, _, _ := newTenant(t)
	x := create(t, tn, CreateInput{Title: "x"})
	for _, name := range []string{"", "a/b", `a\b`, "a\nb", ".", "..", strings.Repeat("x", MaxAttachmentName+1), "\xff"} {
		if _, err := attach(t, tn, alice, x, name); code(err) != model.CodeInvalid {
			t.Fatalf("name %q: %v", name, err)
		}
	}
	if _, err := attach(t, tn, alice, "T-99", "a.txt"); code(err) != model.CodeNotFound {
		t.Fatalf("missing ticket: %v", err)
	}
	must(do(t, tn, alice, func(tx *Tx) (any, error) {
		for range MaxAttachments {
			if _, err := tx.Attach(n(x), AttachInput{Name: "f", ContentType: "text/plain", SHA256: testSum, Object: "o"}); err != nil {
				return nil, err
			}
		}
		return true, nil
	}))
	if _, err := attach(t, tn, alice, x, "one-more"); code(err) != model.CodeInvalid {
		t.Fatalf("over the cap: %v", err)
	}
}

// A failed command leaves no attachment behind and doesn't consume an id.
func TestAttachRollback(t *testing.T) {
	tn, _, _ := newTenant(t)
	x := create(t, tn, CreateInput{Title: "x"})
	before := snapshotJSON(t, tn)
	if _, err := do(t, tn, alice, func(tx *Tx) (any, error) {
		if _, err := tx.Attach(n(x), AttachInput{Name: "a", ContentType: "text/plain", SHA256: testSum, Object: "o"}); err != nil {
			return nil, err
		}
		return tx.Attach(n(x), AttachInput{Name: "a/b", ContentType: "text/plain", SHA256: testSum, Object: "o"})
	}); err == nil {
		t.Fatal("want an error")
	}
	if after := snapshotJSON(t, tn); after != before {
		t.Fatalf("rollback left changes:\n%s\n%s", before, after)
	}
	if r := must(attach(t, tn, alice, x, "a")); r.Attachment != 1 {
		t.Fatalf("id after rollback = %d", r.Attachment)
	}
}

func TestReplayAttachments(t *testing.T) {
	tn, p, _ := newTenant(t)
	x := create(t, tn, CreateInput{Title: "x"})
	y := create(t, tn, CreateInput{Title: "y"})
	must(attach(t, tn, alice, x, "gone with x"))
	keep := must(attach(t, tn, alice, y, "keep.png"))
	drop := must(attach(t, tn, bob, y, "drop.png"))
	must(do(t, tn, bob, func(tx *Tx) (*DeleteResult, error) { return tx.Detach(n(y), drop.Attachment) }))
	must(del(t, tn, admin, x, ver(1)))

	rp := NewReplayer()
	for _, b := range p.batches {
		for _, e := range b.Events {
			if err := rp.Apply(e); err != nil {
				t.Fatal(err)
			}
		}
	}
	live := snapshotJSON(t, tn)
	replayed, _ := json.Marshal(rp.State().Snapshot())
	if string(replayed) != live {
		t.Fatalf("replay differs:\nlive     %s\nreplayed %s", live, replayed)
	}
	got := rp.State().Attachments(n(y))
	if len(got) != 1 || got[0].ID != keep.Attachment || got[0].Object != "o-alice" || rp.State().Attachments(n(x)) != nil {
		t.Fatalf("replayed attachments %+v", rp.State().Snapshot().Attachments)
	}
	if rp.State().nextAttach != drop.Attachment+1 {
		t.Fatalf("replayed next attachment %d", rp.State().nextAttach)
	}
}
