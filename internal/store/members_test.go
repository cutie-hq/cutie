package store

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brendanstennett/quick-ticket/internal/engine"
)

// The members projection survives a reopen and equals a replay of the log,
// which is what `qt admin verify` checks.
func TestMembersRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.db")
	db, tn := open(t, path)
	project(t, tn, "T", "main")
	do(t, tn, "", func(tx *engine.Tx) (any, error) {
		tx.AddMember("ann")
		tx.AddMember("bob")
		return tx.Create(&engine.CreateInput{Title: "a", Assignee: "ann"})
	})
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.RemoveMember("ann") })
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.AddMember("cy"), nil })
	want := snapJSON(t, func() *engine.State {
		var st *engine.State
		_ = tn.Read(func(s *engine.State) error { st = engine.NewState(s.Snapshot()); return nil })
		return st
	}())
	tn.Close()
	db.Close()

	db, tn = open(t, path)
	defer db.Close()
	defer tn.Close()
	var got []engine.Member
	_ = tn.Read(func(s *engine.State) error { got = s.Members(true); return nil })
	if !slices.Equal(got, []engine.Member{{Principal: "ann"}, {Principal: "bob", Current: true}, {Principal: "cy", Current: true}}) {
		t.Fatalf("members after reopen = %+v", got)
	}
	if loaded := verifyReplay(t, db); loaded != want {
		t.Fatalf("reopened state differs:\n%s\nwant\n%s", loaded, want)
	}
	if !strings.Contains(want, `"Members":[{"principal":"ann","current":false}`) {
		t.Fatalf("snapshot JSON lacks members: %s", want)
	}
	actors, err := db.Actors(context.Background())
	if err != nil || !slices.Equal(actors, []string{"alice"}) {
		t.Fatalf("actors = %v, %v", actors, err)
	}
}
