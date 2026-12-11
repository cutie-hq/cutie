package engine

import (
	"math/rand/v2"
	"sort"

	"github.com/cutie-hq/cutie/internal/model"
)

// Avatars is how many sprites the curated avatar set holds
// (web/src/lib/avatars.json). Raising it when sprites are added changes
// nobody's avatar: the new ones are the least used, so they go out first.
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

// BackfillAvatars gives every identity holding a lease now, but no avatar
// yet, its avatar, in ticket order: leases taken before avatars existed
// (T-191). Others get theirs on their next lease.
func (tx *Tx) BackfillAvatars() {
	for _, k := range tx.s.MissingAvatars() {
		tx.seeAgent(k.Principal, k.Agent)
	}
}

// MissingAvatars lists the identities holding a lease that have no avatar,
// in order of the lowest ticket each holds.
func (s *State) MissingAvatars() []AgentKey {
	ns := make([]uint32, 0, len(s.leases))
	for n := range s.leases {
		ns = append(ns, n)
	}
	sort.Slice(ns, func(i, j int) bool { return ns[i] < ns[j] })
	var out []AgentKey
	seen := map[AgentKey]bool{}
	for _, n := range ns {
		l := s.leases[n]
		k := AgentKey{l.Holder, l.Agent}
		if _, ok := s.agents[k]; ok || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, k)
	}
	return out
}
