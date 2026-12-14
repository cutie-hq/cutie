package engine

import (
	"math/rand/v2"
	"sort"
	"strconv"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

// Avatars is how many sprites the curated avatar set holds
// (web/src/lib/avatars.json). Raising it when sprites are added changes
// nobody's avatar: the new ones have never been used, so they join the
// least used.
const Avatars = 50

// AgentKey is an agent identity (T-190): a lease holder's principal and
// the agent, the name of the token it claimed with ("" when the
// principal is the agent).
type AgentKey struct{ Principal, Agent string }

// AgentAvatar is the avatar an agent identity was given, once, on its
// first lease (T-191).
type AgentAvatar struct {
	Principal string `json:"principal"`
	Agent     string `json:"agent,omitempty" jsonschema:"the name of the token the agent claimed with; absent when the principal is the agent"`
	Avatar    uint8  `json:"avatar" jsonschema:"index into the UI's sprite set, from 0"`
}

// Agents lists every identity's avatar, sorted by principal, then agent.
func (s *State) Agents() []AgentAvatar {
	out := make([]AgentAvatar, 0, len(s.agents))
	for k, a := range s.agents {
		out = append(out, AgentAvatar{Principal: k.Principal, Agent: k.Agent, Avatar: a})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Principal != out[j].Principal {
			return out[i].Principal < out[j].Principal
		}
		return out[i].Agent < out[j].Agent
	})
	return out
}

// setAgent records k's avatar (present false forgets it, for undo) and
// keeps the usage counts the picker reads.
func (s *State) setAgent(k AgentKey, avatar uint8, present bool) {
	if old, ok := s.agents[k]; ok && int(old) < len(s.avatarUse) {
		s.avatarUse[old]--
	}
	if !present {
		delete(s.agents, k)
		return
	}
	s.agents[k] = avatar
	if int(avatar) < len(s.avatarUse) {
		s.avatarUse[avatar]++
	}
}

// seeAgent gives identity (principal, agent) an avatar the first time it
// appears: a random one among the least used, so none repeats until all
// are taken. agent.added records it, so replay never picks. A no-op for
// a known identity.
func (tx *Tx) seeAgent(principal, agent string) {
	s := tx.s
	k := AgentKey{principal, agent}
	if _, ok := s.agents[k]; ok {
		return
	}
	least := s.avatarUse[0]
	for _, c := range s.avatarUse {
		least = min(least, c)
	}
	var pick []uint8
	for i, c := range s.avatarUse {
		if c == least {
			pick = append(pick, uint8(i))
		}
	}
	avatar := pick[rand.IntN(len(pick))]
	s.setAgent(k, avatar, true)
	tx.undo = append(tx.undo, func() { s.setAgent(k, 0, false) })
	if tx.dirtyA == nil {
		tx.dirtyA = map[AgentKey]struct{}{}
	}
	tx.dirtyA[k] = struct{}{}
	p := map[string]any{"principal": principal, "avatar": avatar}
	if agent != "" {
		p["agent"] = agent
	}
	tx.emit(model.EvAgentAdded, 0, p)
}

// Outcome is one live outcome comment (T-203): its id, the agent that
// posted it ("" when the principal is the agent; the principal is the
// comment's author), when, and whether its stage passed.
type Outcome struct {
	ID     uint64
	Agent  string `json:",omitempty"`
	At     time.Time
	Passed bool `json:",omitempty"`
}

// outcomeRef is an outcome comment in State.outcomes; at is Unix nanoseconds.
type outcomeRef struct {
	id     uint64
	agent  string
	at     int64
	passed bool
}

// addOutcome records outcome comment id; replay and the Comment op call it
// in id order.
func (s *State) addOutcome(id uint64, agent, outcome string, at time.Time) {
	s.outcomes = append(s.outcomes, outcomeRef{id: id, agent: agent, at: at.UnixNano(), passed: outcome == model.OutcomePassed})
}

// liveOutcomes are the outcome comments whose comment and ticket still exist.
func (s *State) liveOutcomes() []Outcome {
	var out []Outcome
	for _, o := range s.outcomes {
		if r := s.commentOwr[o.id]; s.commentOn(r.n, o.id) {
			out = append(out, Outcome{ID: o.id, Agent: o.agent, At: time.Unix(0, o.at).UTC(), Passed: o.passed})
		}
	}
	return out
}

// AgentsPassed is GET /v1/agents/passed (T-203): every identity's live
// passed outcomes, which the Agent View counts over the tickets in view for
// each desk's score, and the seq they are current at. Its own read, fetched
// when the Agent View opens, so the snapshot every board loads doesn't
// carry the history.
type AgentsPassed struct {
	Seq    uint64        `json:"seq" jsonschema:"the event the pairs are current at: apply comment.added, comment.deleted and ticket.deleted after it"`
	Agents []AgentPassed `json:"agents,omitempty" jsonschema:"each identity with a passed outcome, sorted by principal, then agent"`
	// IDs names each ticket the pairs refer to. Their n is the server's
	// internal number, which events never carry, so a client that keys
	// tickets by id (the web UI) can't map one created after its snapshot.
	IDs map[string]string `json:"ids,omitempty" jsonschema:"the external id (e.g. AUTH-12) of each ticket n the pairs name, keyed by n in decimal"`
}

// AgentPassed is one identity's passed outcomes (T-203).
type AgentPassed struct {
	Principal string      `json:"principal"`
	Agent     string      `json:"agent,omitempty" jsonschema:"the name of the token the outcomes were posted with; absent when the principal is the agent"`
	Passed    [][2]uint64 `json:"passed" jsonschema:"its passed stage outcomes (outcome comments with outcome passed), each [ticket n, comment id], by comment id"`
}

// Passed exports every identity's live passed outcomes at the current seq
// (T-203). Caller holds RLock.
func (s *State) Passed() *AgentsPassed {
	out := &AgentsPassed{Seq: s.seq}
	for k, ps := range s.passedBy() {
		out.Agents = append(out.Agents, AgentPassed{Principal: k.Principal, Agent: k.Agent, Passed: ps})
		for _, p := range ps {
			if out.IDs == nil {
				out.IDs = map[string]string{}
			}
			out.IDs[strconv.FormatUint(p[0], 10)] = s.id(uint32(p[0]))
		}
	}
	sort.Slice(out.Agents, func(i, j int) bool {
		a, b := out.Agents[i], out.Agents[j]
		return a.Principal < b.Principal || a.Principal == b.Principal && a.Agent < b.Agent
	})
	return out
}

// passedBy lists each identity's live passed outcomes, each [ticket n,
// comment id] in comment id order: its desk score (T-203), which the client
// counts over the tickets in view. A deleted comment or ticket drops out.
func (s *State) passedBy() map[AgentKey][][2]uint64 {
	out := map[AgentKey][][2]uint64{}
	for _, o := range s.outcomes {
		if !o.passed {
			continue
		}
		if r := s.commentOwr[o.id]; s.commentOn(r.n, o.id) {
			k := AgentKey{s.principals[r.author], o.agent}
			out[k] = append(out[k], [2]uint64{uint64(r.n), o.id})
		}
	}
	return out
}
