package engine

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

// Hook configuration is event-sourced and replays to the live state; the
// URL and secret never appear in an event; rotation is recorded without
// the secret; a status-only command commits with no event.
func TestHookEventsReplayWithoutSecrets(t *testing.T) {
	tn, p, _ := newTenant(t)
	const url, secret = "https://hooks.example.com/services/T0/B0/token123", "qtwh_s3cret"
	f := HookFilter{Types: []string{"ticket"}, Project: "T"}
	h := must(do(t, tn, admin, func(tx *Tx) (Hook, error) { return tx.CreateHook("h_1", url, secret, f, 3, time.Time{}) }))
	if h.Dest != "https://hooks.example.com" || !h.Enabled || h.CreatedBy != "root" {
		t.Fatalf("created %+v", h)
	}
	off := false
	must(do(t, tn, admin, func(tx *Tx) (Hook, error) { return tx.UpdateHook("h_1", HookUpdate{Enabled: &off}) }))
	// Unchanged fields emit nothing.
	before := len(p.batches)
	must(do(t, tn, admin, func(tx *Tx) (Hook, error) { return tx.UpdateHook("h_1", HookUpdate{Enabled: &off, Filter: &f}) }))
	for _, b := range p.batches[before:] {
		if len(b.Events) > 0 {
			t.Fatalf("a no-op update emitted %v", b.Events)
		}
	}
	must(do(t, tn, admin, func(tx *Tx) (bool, error) { return true, tx.RotateHookSecret("h_1", "qtwh_new") }))
	url2 := "https://other.example.org/x"
	must(do(t, tn, admin, func(tx *Tx) (Hook, error) { return tx.UpdateHook("h_1", HookUpdate{URL: &url2}) }))
	must(do(t, tn, admin, func(tx *Tx) (Hook, error) { return tx.CreateHook("h_2", url, secret, HookFilter{}, 0, time.Time{}) }))
	must(do(t, tn, admin, func(tx *Tx) (bool, error) { return true, tx.DeleteHook("h_2") }))

	// The deliverer's cursor: no event, still committed.
	before = len(p.batches)
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	must(do(t, tn, SystemActor, func(tx *Tx) (bool, error) { return true, tx.SetHookStatus("h_1", HookStatus{Cursor: 9, CursorTS: at}) }))
	if len(p.batches) != before+1 || len(p.batches[before].Events) != 0 || p.batches[before].HookStatus["h_1"].Cursor != 9 {
		t.Fatalf("status-only command: %d batches, last %+v", len(p.batches)-before, p.batches[len(p.batches)-1])
	}

	var types []string
	rp := NewReplayer()
	for _, b := range p.batches {
		for _, e := range b.Events {
			if strings.Contains(string(e.Payload), "token123") || strings.Contains(string(e.Payload), "s3cret") ||
				strings.Contains(string(e.Payload), "qtwh_new") || strings.Contains(string(e.Payload), "/x") {
				t.Fatalf("%s leaks the URL or secret: %s", e.Type, e.Payload)
			}
			if strings.HasPrefix(e.Type, "hook.") {
				types = append(types, e.Type+" "+string(e.Payload))
			}
			must0(t, rp.Apply(e))
		}
	}
	want := []string{
		`hook.created {"hook":"h_1","dest":"https://hooks.example.com","url_sha256":"` + h.URLSHA256 + `","filter":{"types":["ticket"],"project":"T"},"enabled":true}`,
		`hook.updated {"hook":"h_1","enabled":false}`,
		`hook.updated {"hook":"h_1","secret_rotated":true}`,
	}
	for i, w := range want {
		if types[i] != w {
			t.Errorf("event %d = %s\nwant      %s", i, types[i], w)
		}
	}
	got, _ := json.Marshal(rp.State().Snapshot())
	if live := snapshotJSON(t, tn); string(got) != live {
		t.Fatalf("replay differs:\nlive     %s\nreplayed %s", live, got)
	}
	_ = tn.Read(func(s *State) error {
		hk, sec, st, ok := s.Hook("h_1")
		if !ok || hk.Dest != "https://other.example.org" || sec.URL != url2 || sec.Secret != "qtwh_new" || st.Cursor != 9 {
			t.Errorf("h_1 = %+v %+v %+v", hk, sec, st)
		}
		if _, _, _, ok := s.Hook("h_2"); ok {
			t.Error("h_2 survived its delete")
		}
		return nil
	})
}

// Enabling a failing hook clears the failing state; a missing hook is
// not_found; a failed command rolls a create back completely.
func TestHookEnableClearsFailingAndRollsBack(t *testing.T) {
	tn, _, _ := newTenant(t)
	must(do(t, tn, admin, func(tx *Tx) (Hook, error) {
		return tx.CreateHook("h_1", "https://a.example", "s", HookFilter{}, 0, time.Time{})
	}))
	must(do(t, tn, SystemActor, func(tx *Tx) (bool, error) {
		return true, tx.SetHookStatus("h_1", HookStatus{Cursor: 4, FailingSince: time.Now(), LastError: "HTTP 500"})
	}))
	on := true
	must(do(t, tn, admin, func(tx *Tx) (Hook, error) { return tx.UpdateHook("h_1", HookUpdate{Enabled: &on}) }))
	_ = tn.Read(func(s *State) error {
		if _, _, st, _ := s.Hook("h_1"); st.Failing() || st.LastError != "" || st.Cursor != 4 {
			t.Errorf("status after enable = %+v", st)
		}
		return nil
	})
	if _, err := do(t, tn, admin, func(tx *Tx) (bool, error) { return true, tx.DeleteHook("nope") }); code(err) != model.CodeNotFound {
		t.Fatalf("delete missing: %v", err)
	}
	_, err := tn.Do(t.Context(), admin, "", func(tx *Tx) (any, error) {
		if _, err := tx.CreateHook("h_2", "https://b.example", "s", HookFilter{}, 0, time.Time{}); err != nil {
			return nil, err
		}
		return nil, model.Invalid("later step failed")
	})
	if err == nil {
		t.Fatal("expected failure")
	}
	_ = tn.Read(func(s *State) error {
		if _, _, _, ok := s.Hook("h_2"); ok || len(s.hookSecret) != 1 || len(s.hookStatus) != 1 {
			t.Errorf("rolled-back create left state: %v %v", s.hookSecret, s.hookStatus)
		}
		return nil
	})
}
