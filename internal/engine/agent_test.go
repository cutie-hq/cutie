package engine

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

// A lease records which of the holder's agents took it: the actor's Agent,
// the name of its token (T-190). It rides the lease.acquired event, the
// views and the board, survives a heartbeat and a hold-advance, names the
// agent in lease_held errors, and replays. An actor without one leaves it out.
func TestLeaseAgent(t *testing.T) {
	tn, p, _ := newTenant(t)
	fizz := alice
	fizz.Agent = "fizz"
	a := create(t, tn, CreateInput{Title: "A"})
	b := create(t, tn, CreateInput{Title: "B"})

	if v := claim(t, tn, fizz, ClaimInput{}); v == nil || v.ID != a || v.Lease == nil || v.Lease.Agent != "fizz" || v.Lease.Holder != "alice" {
		t.Fatalf("claim view = %+v", v)
	}
	claimIDs(t, tn, alice, b) // no agent: the holder is the agent
	// Each claim's last event is its lease.acquired (a new identity's agent.added comes first, T-191).
	evs := p.batches[len(p.batches)-2].Events
	ev := evs[len(evs)-1]
	var pl map[string]any
	_ = json.Unmarshal(ev.Payload, &pl)
	if ev.Type != model.EvLeaseAcquired || pl["agent"] != "fizz" {
		t.Fatalf("event %s %s", ev.Type, ev.Payload)
	}
	if evs := p.batches[len(p.batches)-1].Events; strings.Contains(string(evs[len(evs)-1].Payload), "agent") {
		t.Fatalf("an agentless lease.acquired carries agent: %s", evs[len(evs)-1].Payload)
	}

	// A sibling agent of the same principal may still renew it; the agent stays.
	must(do(t, tn, alice, func(tx *Tx) (*LeaseResult, error) { return tx.Heartbeat(n(a)) }))
	// A hold-advance keeps the lease, its agent too, whoever of alice's agents moves it.
	res := must(advanceHold(t, tn, alice, a, "in_progress"))
	if res.Lease == nil || res.Lease.Agent != "fizz" {
		t.Fatalf("hold lease = %+v", res.Lease)
	}

	_, err := do(t, tn, bob, func(tx *Tx) (*WriteResult, error) { return tx.Release(n(a)) })
	if code(err) != model.CodeLeaseHeld || !strings.Contains(err.Error(), "leased by alice (fizz)") {
		t.Fatalf("release by bob: %v", err)
	}
	if e, ok := err.(*model.Error); !ok || e.Extra["agent"] != "fizz" {
		t.Fatalf("lease_held detail: %+v", err)
	}

	var live string
	must0(t, tn.Read(func(s *State) error {
		v, err := s.Get(n(a), DefaultFields|FLease)
		if err != nil || v.Lease == nil || v.Lease.Agent != "fizz" {
			t.Fatalf("get = %+v %v", v, err)
		}
		if v, _ := s.Get(n(b), DefaultFields|FLease); v.Lease == nil || v.Lease.Agent != "" {
			t.Fatalf("agentless get = %+v", v)
		}
		for _, r := range s.Board(time.Time{}).Tickets {
			if want := map[uint32]string{n(a): "fizz", n(b): ""}[r.N]; r.Lease == nil || r.Lease.Agent != want {
				t.Fatalf("board lease %d = %+v, want agent %q", r.N, r.Lease, want)
			}
		}
		if why := s.whyNotClaimable(n(a)); !strings.HasPrefix(why, "leased by alice (fizz) until") {
			t.Fatalf("why = %q", why)
		}
		bj, _ := json.Marshal(s.Snapshot())
		live = string(bj)
		return nil
	}))

	rp := NewReplayer()
	p.mu.Lock()
	for _, bt := range p.batches {
		for _, e := range bt.Events {
			if err := rp.Apply(e); err != nil {
				t.Fatal(err)
			}
		}
	}
	p.mu.Unlock()
	if bj, _ := json.Marshal(rp.State().Snapshot()); string(bj) != live {
		t.Fatalf("replay mismatch:\n%s\n%s", live, bj)
	}
	if l := rp.State().leases[n(a)]; l == nil || l.Agent != "fizz" {
		t.Fatalf("replayed lease = %+v", l)
	}
}
