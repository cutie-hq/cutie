package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

// agentEvents returns the agent.added events committed so far.
func agentEvents(p *memPersist) []model.Event {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []model.Event
	for _, b := range p.batches {
		for _, e := range b.Events {
			if e.Type == model.EvAgentAdded {
				out = append(out, e)
			}
		}
	}
	return out
}

// replayAll replays every committed event into a fresh state.
func replayAll(t *testing.T, p *memPersist) *State {
	t.Helper()
	rp := NewReplayer()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, b := range p.batches {
		for _, e := range b.Events {
			if err := rp.Apply(e); err != nil {
				t.Fatal(err)
			}
		}
	}
	return rp.State()
}

// An agent identity (holder, agent) gets an avatar on its first lease, in
// an agent.added ahead of the lease.acquired: a random one among the
// least used, so none repeats until all are taken (T-191). Later leases,
// heartbeats and hold-advances add none, and replay reproduces them.
func TestAgentAvatars(t *testing.T) {
	tn, p, _ := newTenant(t)
	const k = Avatars + 10
	ids := make([]string, k+1)
	for i := range ids {
		ids[i] = create(t, tn, CreateInput{Title: fmt.Sprint(i)})
	}

	// (alice, "") is the principal as its own agent; (alice, "a0") is another identity.
	claimIDs(t, tn, alice, ids[k])
	for i := range k {
		a := alice
		a.Agent = fmt.Sprint("a", i)
		claimIDs(t, tn, a, ids[i])
	}
	evs := agentEvents(p)
	if len(evs) != k+1 {
		t.Fatalf("%d agent.added events, want %d", len(evs), k+1)
	}
	// The identity's agent.added comes just before its first lease.acquired, in the same commit.
	first := p.batches[len(p.batches)-1].Events
	if len(first) != 2 || first[0].Type != model.EvAgentAdded || first[1].Type != model.EvLeaseAcquired || first[0].Ticket != 0 {
		t.Fatalf("claim batch = %+v", first)
	}
	var pl map[string]any
	_ = json.Unmarshal(first[0].Payload, &pl)
	if pl["principal"] != "alice" || pl["agent"] != fmt.Sprint("a", k-1) {
		t.Fatalf("agent.added payload %s", first[0].Payload)
	}
	if ev := evs[0]; strings.Contains(string(ev.Payload), `"agent"`) {
		t.Fatalf("the principal's own identity carries an agent: %s", ev.Payload)
	}

	var board []AgentAvatar
	must0(t, tn.Read(func(s *State) error {
		board = s.Board(time.Time{}).Agents
		return nil
	}))
	if len(board) != k+1 {
		t.Fatalf("board agents = %d, want %d", len(board), k+1)
	}
	use := map[uint8]int{}
	for i, e := range evs {
		var pl struct{ Avatar uint8 }
		_ = json.Unmarshal(e.Payload, &pl)
		use[pl.Avatar]++
		if i < Avatars && use[pl.Avatar] > 1 {
			t.Fatalf("avatar %d repeated at identity %d, before all %d were taken", pl.Avatar, i, Avatars)
		}
	}
	for a := range uint8(Avatars) {
		if c := use[a]; c < 1 || c > 2 {
			t.Fatalf("avatar %d used %d times over %d identities: not least-used", a, c, k+1)
		}
	}

	// The same identity again: no new avatar, on a lease, a heartbeat or a hold-advance.
	a3 := alice
	a3.Agent = "a3"
	extra := create(t, tn, CreateInput{Title: "again"})
	claimIDs(t, tn, a3, extra)
	must(do(t, tn, a3, func(tx *Tx) (*LeaseResult, error) { return tx.Heartbeat(n(extra)) }))
	must(advanceHold(t, tn, a3, extra, "in_progress"))
	if got := len(agentEvents(p)); got != k+1 {
		t.Fatalf("a known identity got another avatar: %d events", got)
	}

	// A rolled-back claim leaves no avatar behind. Every other ticket is
	// leased, so the claim takes this one, giving ghost an avatar first.
	create(t, tn, CreateInput{Title: "rolled back"})
	ghost := alice
	ghost.Agent = "ghost"
	changed := errors.New("changed my mind")
	_, err := tn.Do(t.Context(), ghost, "", func(tx *Tx) (any, error) {
		r, err := tx.Claim(&ClaimInput{})
		if err != nil {
			return nil, err
		}
		if r.Ticket == nil {
			return nil, errors.New("claimed nothing")
		}
		return nil, changed
	})
	if err != changed {
		t.Fatalf("claim = %v, want the forced rollback", err)
	}
	must0(t, tn.Read(func(s *State) error {
		if _, ok := s.agents[AgentKey{"alice", "ghost"}]; ok {
			t.Fatal("a rolled-back claim kept its avatar")
		}
		var total uint32
		for _, c := range s.avatarUse {
			total += c
		}
		if total != k+1 {
			t.Fatalf("avatar use totals %d, want %d", total, k+1)
		}
		return nil
	}))

	live := snapshotJSON(t, tn)
	rs := replayAll(t, p)
	if bj, _ := json.Marshal(rs.Snapshot()); string(bj) != live {
		t.Fatalf("replay mismatch:\n%s\n%s", live, bj)
	}
	if bj, _ := json.Marshal(rs.Board(time.Time{}).Agents); string(bj) != mustJSON(board) {
		t.Fatalf("replayed board agents differ")
	}
	// A loaded snapshot rebuilds the usage counts the picker reads.
	if NewState(rs.Snapshot()).avatarUse != rs.avatarUse {
		t.Fatal("usage counts differ after a reload")
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// The UI's sprite set has exactly Avatars sprites of 8×8, so an index the
// server gives always draws.
func TestAvatarSpriteSet(t *testing.T) {
	raw, err := os.ReadFile("../../web/src/lib/avatars.json")
	if err != nil {
		t.Fatal(err)
	}
	var sprites [][]string
	if err := json.Unmarshal(raw, &sprites); err != nil {
		t.Fatal(err)
	}
	if len(sprites) != Avatars {
		t.Fatalf("%d sprites, want %d", len(sprites), Avatars)
	}
	seen := map[string]int{}
	for i, s := range sprites {
		if len(s) != 8 {
			t.Fatalf("sprite %d has %d rows", i, len(s))
		}
		for _, row := range s {
			if len(row) != 8 || strings.Trim(row, ".#om") != "" {
				t.Fatalf("sprite %d row %q: want 8 of . # o m", i, row)
			}
		}
		key := strings.Join(s, "")
		if j, ok := seen[key]; ok {
			t.Fatalf("sprites %d and %d are the same", j, i)
		}
		seen[key] = i
	}
}
