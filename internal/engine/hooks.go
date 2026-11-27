package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

// Outbound webhooks (T-101). A hook's configuration is event-sourced
// (hook.created / hook.updated / hook.deleted), so history shows who
// pointed the board's data where. Two things are not: the full URL and
// the signing secret live in a side table (a webhook URL can carry a
// credential, and every reader sees the log), and the delivery status
// (cursor, failing) is a non-event write the deliverer makes through the
// Tenant. Neither is a projection of events; `qt admin verify` skips them.

// MaxHooks bounds a workspace's hooks.
const MaxHooks = 50

// HookFilter selects the events a hook receives: the watch filter's
// fields, stored canonical (ids canonical, lists sorted).
type HookFilter struct {
	Types         []string `json:"types,omitempty"`
	IDs           []string `json:"ids,omitempty"`
	Project       string   `json:"project,omitempty"`
	ExcludeActors []string `json:"exclude_actors,omitempty"`
}

func (f HookFilter) equal(o HookFilter) bool {
	return slices.Equal(f.Types, o.Types) && slices.Equal(f.IDs, o.IDs) && f.Project == o.Project &&
		slices.Equal(f.ExcludeActors, o.ExcludeActors)
}

// Hook is a hook's event-sourced configuration. Dest is the URL's origin
// (which system receives the data) and URLSHA256 tells URL changes apart;
// the URL itself is in HookSecret.
type Hook struct {
	ID        string     `json:"id"`
	Dest      string     `json:"dest"`
	URLSHA256 string     `json:"url_sha256"`
	Filter    HookFilter `json:"filter"`
	Enabled   bool       `json:"enabled"`
	CreatedBy string     `json:"created_by"`
	CreatedAt time.Time  `json:"created_at"`
}

// HookSecret is what delivery needs that must stay out of the log.
type HookSecret struct {
	URL    string
	Secret string
}

// HookStatus is a hook's delivery state: the seq (and its event's
// timestamp) of the last event it delivered, and, while failing, since
// when and why. A non-event write.
type HookStatus struct {
	Cursor       uint64
	CursorTS     time.Time
	FailingSince time.Time // zero: not failing
	LastError    string
}

// Failing reports whether delivery is paused after a sustained failure.
func (h HookStatus) Failing() bool { return !h.FailingSince.IsZero() }

// HookDest is u's origin (scheme://host[:port]) and the hex sha256 of u.
func HookDest(u string) (dest, sum string) {
	h := sha256.Sum256([]byte(u))
	if p, err := url.Parse(u); err == nil {
		dest = p.Scheme + "://" + p.Host
	}
	return dest, hex.EncodeToString(h[:])
}

// Hooks lists the workspace's hooks by id.
func (s *State) Hooks() []Hook {
	out := make([]Hook, 0, len(s.hooks))
	for _, h := range s.hooks {
		out = append(out, *h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Hook returns hook id with its secret and delivery status.
func (s *State) Hook(id string) (Hook, HookSecret, HookStatus, bool) {
	h := s.hooks[id]
	if h == nil {
		return Hook{}, HookSecret{}, HookStatus{}, false
	}
	return *h, s.hookSecret[id], s.hookStatus[id], true
}

func (s *State) setHook(id string, h *Hook) {
	if h == nil {
		delete(s.hooks, id)
	} else {
		s.hooks[id] = h
	}
}

// setHook installs (nil: removes) hook id, journaling the previous entry.
// Entries are replaced, never mutated.
func (tx *Tx) setHook(id string, h *Hook) {
	s := tx.s
	prev := s.hooks[id]
	s.setHook(id, h)
	tx.undo = append(tx.undo, func() { s.setHook(id, prev) })
	tx.markHook(&tx.dirtyH, id)
}

func (tx *Tx) setHookSecret(id string, v *HookSecret) {
	s := tx.s
	prev, had := s.hookSecret[id]
	if v == nil {
		delete(s.hookSecret, id)
	} else {
		s.hookSecret[id] = *v
	}
	tx.undo = append(tx.undo, func() {
		if had {
			s.hookSecret[id] = prev
		} else {
			delete(s.hookSecret, id)
		}
	})
	tx.markHook(&tx.dirtyHK, id)
}

func (tx *Tx) setHookStatus(id string, v *HookStatus) {
	s := tx.s
	prev, had := s.hookStatus[id]
	if v == nil {
		delete(s.hookStatus, id)
	} else {
		s.hookStatus[id] = *v
	}
	tx.undo = append(tx.undo, func() {
		if had {
			s.hookStatus[id] = prev
		} else {
			delete(s.hookStatus, id)
		}
	})
	tx.markHook(&tx.dirtyHS, id)
}

func (tx *Tx) markHook(m *map[string]struct{}, id string) {
	if *m == nil {
		*m = map[string]struct{}{}
	}
	(*m)[id] = struct{}{}
}

func hookNotFound(id string) error {
	return model.NotFound("no hook %q", id).WithHint("GET /v1/hooks lists them")
}

// HookPayload is the payload of hook.* events. It never carries the URL
// or the secret.
type HookPayload struct {
	Hook          string      `json:"hook"`
	Dest          string      `json:"dest,omitempty"`
	URLSHA256     string      `json:"url_sha256,omitempty"`
	Filter        *HookFilter `json:"filter,omitempty"`
	Enabled       *bool       `json:"enabled,omitempty"`
	SecretRotated bool        `json:"secret_rotated,omitempty"`
}

// CreateHook adds an enabled hook delivering from cursor (whose event has
// timestamp cursorTS): hook.created. The caller validates the URL and
// canonicalises the filter.
func (tx *Tx) CreateHook(id, u, secret string, f HookFilter, cursor uint64, cursorTS time.Time) (Hook, error) {
	s := tx.s
	if s.hooks[id] != nil {
		return Hook{}, model.Conflict("hook %q exists", id)
	}
	if len(s.hooks) >= MaxHooks {
		return Hook{}, model.Invalid("a workspace has at most %d hooks", MaxHooks).WithHint("delete one first (DELETE /v1/hooks/{id})")
	}
	dest, sum := HookDest(u)
	h := &Hook{ID: id, Dest: dest, URLSHA256: sum, Filter: f, Enabled: true, CreatedBy: tx.actor.Name, CreatedAt: tx.now}
	tx.setHook(id, h)
	tx.setHookSecret(id, &HookSecret{URL: u, Secret: secret})
	tx.setHookStatus(id, &HookStatus{Cursor: cursor, CursorTS: cursorTS})
	on := true
	tx.emit(model.EvHookCreated, 0, HookPayload{Hook: id, Dest: dest, URLSHA256: sum, Filter: &f, Enabled: &on})
	return *h, nil
}

// HookUpdate changes a hook; nil fields are unchanged.
type HookUpdate struct {
	URL     *string
	Filter  *HookFilter
	Enabled *bool
}

// UpdateHook applies in: hook.updated with the changed fields, or nothing
// when nothing changed. Enabling a hook also clears a failing state (a
// non-event write), so delivery resumes from its cursor.
func (tx *Tx) UpdateHook(id string, in HookUpdate) (Hook, error) {
	s := tx.s
	old := s.hooks[id]
	if old == nil {
		return Hook{}, hookNotFound(id)
	}
	nh := *old
	p := HookPayload{Hook: id}
	changed := false
	if in.URL != nil {
		sec := s.hookSecret[id]
		if *in.URL != sec.URL {
			nh.Dest, nh.URLSHA256 = HookDest(*in.URL)
			sec.URL = *in.URL
			tx.setHookSecret(id, &sec)
			p.Dest, p.URLSHA256 = nh.Dest, nh.URLSHA256
			changed = true
		}
	}
	if in.Filter != nil && !in.Filter.equal(old.Filter) {
		f := *in.Filter
		nh.Filter, p.Filter = f, &f
		changed = true
	}
	if in.Enabled != nil {
		if *in.Enabled != old.Enabled {
			nh.Enabled = *in.Enabled
			p.Enabled = in.Enabled
			changed = true
		}
		if st := s.hookStatus[id]; *in.Enabled && st.Failing() {
			st.FailingSince, st.LastError = time.Time{}, ""
			tx.setHookStatus(id, &st)
		}
	}
	if changed {
		tx.setHook(id, &nh)
		tx.emit(model.EvHookUpdated, 0, p)
	}
	return nh, nil
}

// RotateHookSecret replaces the signing secret: hook.updated with
// secret_rotated and no secret, so history shows who rotated.
func (tx *Tx) RotateHookSecret(id, secret string) error {
	s := tx.s
	if s.hooks[id] == nil {
		return hookNotFound(id)
	}
	sec := s.hookSecret[id]
	sec.Secret = secret
	tx.setHookSecret(id, &sec)
	tx.emit(model.EvHookUpdated, 0, HookPayload{Hook: id, SecretRotated: true})
	return nil
}

// DeleteHook removes a hook, its secret and its status: hook.deleted.
func (tx *Tx) DeleteHook(id string) error {
	s := tx.s
	if s.hooks[id] == nil {
		return hookNotFound(id)
	}
	tx.setHook(id, nil)
	tx.setHookSecret(id, nil)
	tx.setHookStatus(id, nil)
	tx.emit(model.EvHookDeleted, 0, HookPayload{Hook: id})
	return nil
}

// ReadHook calls fn with hook id as this command sees it; false when
// there is no such hook.
func (tx *Tx) ReadHook(id string, fn func(Hook, HookSecret, HookStatus)) bool {
	h, sec, st, ok := tx.s.Hook(id)
	if ok {
		fn(h, sec, st)
	}
	return ok
}

// SetHookStatus records a hook's delivery state. It emits no event: the
// write rides the group commit like an idempotency record.
func (tx *Tx) SetHookStatus(id string, st HookStatus) error {
	if tx.s.hooks[id] == nil {
		return hookNotFound(id)
	}
	tx.setHookStatus(id, &st)
	return nil
}

// applyHook folds a hook.* event into replayed state.
func (s *State) applyHook(e *model.Event) error {
	var p HookPayload
	if err := json.Unmarshal(e.Payload, &p); err != nil || p.Hook == "" {
		return fmt.Errorf("event %d: %s needs a hook id", e.Seq, e.Type)
	}
	switch e.Type {
	case model.EvHookCreated:
		h := &Hook{ID: p.Hook, Dest: p.Dest, URLSHA256: p.URLSHA256, CreatedBy: e.Actor, CreatedAt: e.TS}
		if p.Filter != nil {
			h.Filter = *p.Filter
		}
		h.Enabled = p.Enabled != nil && *p.Enabled
		s.hooks[p.Hook] = h
	case model.EvHookUpdated:
		old := s.hooks[p.Hook]
		if old == nil {
			return fmt.Errorf("event %d: %s of unknown hook %q", e.Seq, e.Type, p.Hook)
		}
		nh := *old
		if p.Dest != "" {
			nh.Dest, nh.URLSHA256 = p.Dest, p.URLSHA256
		}
		if p.Filter != nil {
			nh.Filter = *p.Filter
		}
		if p.Enabled != nil {
			nh.Enabled = *p.Enabled
		}
		s.hooks[p.Hook] = &nh
	case model.EvHookDeleted:
		delete(s.hooks, p.Hook)
	}
	return nil
}
