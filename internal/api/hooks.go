package api

import (
	"context"
	"net/http"
	"sort"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/engine"
	"github.com/brendanstennett/quick-ticket/internal/hooks"
	"github.com/brendanstennett/quick-ticket/internal/model"
	"github.com/brendanstennett/quick-ticket/internal/tenant"
)

// Outbound webhooks (T-101): admin routes over the workspace's hooks. The
// configuration is event-sourced (engine/hooks.go); delivery is the
// hooks.Manager's.

// HookView is a hook as the admin API shows it. The URL and secret are
// never listed: the URL can carry a credential, dest names the system.
type HookView struct {
	ID     string            `json:"id"`
	Dest   string            `json:"dest"`
	Filter engine.HookFilter `json:"filter,omitzero"`
	// State: enabled delivers; disabled is switched off by an admin;
	// failing paused itself after a sustained outage or a cursor_reset
	// (last_error says which) until an admin re-enables or resets it.
	State  string `json:"state" enum:"enabled,disabled,failing"`
	Cursor uint64 `json:"cursor"`
	// Lag is how many events the log holds past the cursor.
	Lag          uint64     `json:"lag,omitempty"`
	LastError    string     `json:"last_error,omitempty"`
	FailingSince *time.Time `json:"failing_since,omitempty"`
	// RetryingSince is when the current run of failed attempts began
	// (still enabled, retrying with backoff).
	RetryingSince *time.Time `json:"retrying_since,omitempty"`
	CreatedBy     string     `json:"created_by"`
	CreatedAt     time.Time  `json:"created_at"`
}

type hooksResp struct {
	Hooks []HookView `json:"hooks"`
}

// HookCreated is a new hook with its URL and signing secret. The secret is
// shown only here and when rotated.
type HookCreated struct {
	HookView
	URL    string `json:"url"`
	Secret string `json:"secret"`
}

type hookCreateReq struct {
	// URL receives the POSTs: http(s), public addresses only unless the
	// server allows private ones.
	URL string `json:"url"`
	// Filter is the watch filter (types, ids, project, exclude_actors);
	// absent delivers every event.
	Filter *engine.HookFilter `json:"filter,omitempty"`
	// Since delivers from after this seq instead of from the log head.
	Since *uint64 `json:"since,omitempty"`
}

type hookPatchReq struct {
	URL    *string            `json:"url,omitempty"`
	Filter *engine.HookFilter `json:"filter,omitempty"`
	// Enabled false stops delivery; true resumes it from the cursor,
	// clearing a failing state (the backlog is delivered).
	Enabled *bool `json:"enabled,omitempty"`
}

// HookReset reports a cursor reset: the events after from, through
// cursor, were skipped.
type HookReset struct {
	From   uint64 `json:"from"`
	Cursor uint64 `json:"cursor"`
}

// HookSecretRotated is a hook's new signing secret.
type HookSecretRotated struct {
	Secret string `json:"secret"`
}

func hookView(hk engine.Hook, st engine.HookStatus, head uint64, live *hooks.Live) HookView {
	v := HookView{ID: hk.ID, Dest: hk.Dest, Filter: hk.Filter, Cursor: st.Cursor, LastError: st.LastError,
		CreatedBy: hk.CreatedBy, CreatedAt: hk.CreatedAt}
	switch {
	case !hk.Enabled:
		v.State = "disabled"
	case st.Failing():
		v.State = "failing"
		t := st.FailingSince
		v.FailingSince = &t
	default:
		v.State = "enabled"
	}
	if live != nil {
		v.Cursor = max(v.Cursor, live.Cursor)
		if live.LastError != "" {
			v.LastError = live.LastError
			t := live.RetryingSince.UTC()
			v.RetryingSince = &t
		}
	}
	if head > v.Cursor {
		v.Lag = head - v.Cursor
	}
	return v
}

func (s *Server) hookHandle(r *http.Request) (*tenant.Handle, error) {
	return s.Svc.handle(r.Context(), actor(r), model.ScopeAdmin)
}

// hookFilter canonicalises f through the watch filter: ids against the
// workspace, the project must exist, me is the caller.
func (s *Server) hookFilter(ctx context.Context, a model.Actor, f *engine.HookFilter) (engine.HookFilter, error) {
	if f == nil {
		return engine.HookFilter{}, nil
	}
	v := map[string][]string{"types": f.Types, "ids": f.IDs, "exclude_actors": f.ExcludeActors}
	if f.Project != "" {
		v["project"] = []string{f.Project}
	}
	wf, err := s.Svc.WatchFilter(ctx, a, v)
	if err != nil {
		return engine.HookFilter{}, err
	}
	keys := func(m map[string]bool) []string {
		if len(m) == 0 {
			return nil
		}
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	return engine.HookFilter{Types: keys(wf.Types), IDs: keys(wf.IDs), Project: wf.Project, ExcludeActors: keys(wf.NotActors)}, nil
}

// reconfigure runs write with the hook's deliverer stopped (see
// hooks.Manager.Reconfigure).
func (s *Server) reconfigure(h *tenant.Handle, id string, rebaseline bool, write func() error) error {
	if s.Svc.Hooks == nil {
		return write()
	}
	return s.Svc.Hooks.Reconfigure(h, id, rebaseline, write)
}

func (s *Server) allowPrivateHooks() bool {
	return s.Svc.Hooks == nil || s.Svc.Hooks.AllowPrivate()
}

func (s *Server) listHooks(w http.ResponseWriter, r *http.Request) error {
	h, err := s.hookHandle(r)
	if err != nil {
		return err
	}
	head := h.Hub.Last()
	out := hooksResp{Hooks: []HookView{}}
	err = h.Tenant.Read(func(st *engine.State) error {
		for _, hk := range st.Hooks() {
			_, _, status, _ := st.Hook(hk.ID)
			var live *hooks.Live
			if s.Svc.Hooks != nil {
				if l, ok := s.Svc.Hooks.Live(h.ID, hk.ID); ok {
					live = &l
				}
			}
			out.Hooks = append(out.Hooks, hookView(hk, status, head, live))
		}
		return nil
	})
	if err != nil {
		return err
	}
	writeJSON(w, 200, out)
	return nil
}

func (s *Server) createHook(w http.ResponseWriter, r *http.Request) error {
	var in hookCreateReq
	if err := decode(r, &in); err != nil {
		return err
	}
	ctx, a := r.Context(), actor(r)
	h, err := s.hookHandle(r)
	if err != nil {
		return err
	}
	if err := hooks.CheckURL(ctx, in.URL, s.allowPrivateHooks()); err != nil {
		return err
	}
	f, err := s.hookFilter(ctx, a, in.Filter)
	if err != nil {
		return err
	}
	head := h.Hub.Last()
	cursor := head
	if in.Since != nil {
		if *in.Since > head {
			return model.Invalid("since %d is past the log head (%d)", *in.Since, head)
		}
		cursor = *in.Since
	}
	var ts time.Time
	if e, ok, err := h.Hub.EventAt(ctx, cursor); err != nil {
		return err
	} else if ok {
		ts = e.TS
	}
	id, secret := hooks.NewID(), hooks.NewSecret()
	var res engine.Result
	err = s.reconfigure(h, id, false, func() error {
		var err error
		res, err = s.Svc.Write(ctx, a, model.ScopeAdmin, idem(r), func(tx *engine.Tx) (any, error) {
			hk, err := tx.CreateHook(id, in.URL, secret, f, cursor, ts)
			if err != nil {
				return nil, err
			}
			v := hookView(hk, engine.HookStatus{Cursor: cursor}, head, nil)
			return HookCreated{HookView: v, URL: in.URL, Secret: secret}, nil
		})
		return err
	})
	if err != nil {
		return err
	}
	writeResult(w, 201, res)
	return nil
}

func (s *Server) updateHook(w http.ResponseWriter, r *http.Request) error {
	var in hookPatchReq
	if err := decode(r, &in); err != nil {
		return err
	}
	ctx, a, id := r.Context(), actor(r), r.PathValue("id")
	h, err := s.hookHandle(r)
	if err != nil {
		return err
	}
	if in.URL != nil {
		if err := hooks.CheckURL(ctx, *in.URL, s.allowPrivateHooks()); err != nil {
			return err
		}
	}
	up := engine.HookUpdate{URL: in.URL, Enabled: in.Enabled}
	if in.Filter != nil {
		f, err := s.hookFilter(ctx, a, in.Filter)
		if err != nil {
			return err
		}
		up.Filter = &f
	}
	// Re-enabling a failing hook re-baselines its restore mark: after a
	// cursor_reset, the admin has chosen to deliver from the cursor.
	var failing bool
	h.Tenant.Read(func(st *engine.State) error {
		_, _, status, _ := st.Hook(id)
		failing = status.Failing()
		return nil
	})
	rebase := failing && in.Enabled != nil && *in.Enabled
	head := h.Hub.Last()
	var res engine.Result
	err = s.reconfigure(h, id, rebase, func() error {
		var err error
		res, err = s.Svc.Write(ctx, a, model.ScopeAdmin, idem(r), func(tx *engine.Tx) (any, error) {
			hk, err := tx.UpdateHook(id, up)
			if err != nil {
				return nil, err
			}
			var st engine.HookStatus
			tx.ReadHook(id, func(_ engine.Hook, _ engine.HookSecret, s engine.HookStatus) { st = s })
			return hookView(hk, st, head, nil), nil
		})
		return err
	})
	if err != nil {
		return err
	}
	writeResult(w, 200, res)
	return nil
}

func (s *Server) resetHook(w http.ResponseWriter, r *http.Request) error {
	if err := decode(r, &struct{}{}); err != nil {
		return err
	}
	ctx, a, id := r.Context(), actor(r), r.PathValue("id")
	h, err := s.hookHandle(r)
	if err != nil {
		return err
	}
	var res engine.Result
	err = s.reconfigure(h, id, true, func() error {
		// Read the head with the deliverer stopped: it can't have
		// delivered past it, so the cursor never moves backwards.
		head := h.Hub.Last()
		var ts time.Time
		if e, ok, err := h.Hub.EventAt(ctx, head); err != nil {
			return err
		} else if ok {
			ts = e.TS
		}
		var err error
		res, err = s.Svc.Write(ctx, a, model.ScopeAdmin, idem(r), func(tx *engine.Tx) (any, error) {
			var from uint64
			found := tx.ReadHook(id, func(_ engine.Hook, _ engine.HookSecret, st engine.HookStatus) { from = st.Cursor })
			if !found {
				return nil, model.NotFound("no hook %q", id)
			}
			if err := tx.SetHookStatus(id, engine.HookStatus{Cursor: head, CursorTS: ts}); err != nil {
				return nil, err
			}
			return HookReset{From: from, Cursor: head}, nil
		})
		return err
	})
	if err != nil {
		return err
	}
	writeResult(w, 200, res)
	return nil
}

func (s *Server) rotateHookSecret(w http.ResponseWriter, r *http.Request) error {
	if err := decode(r, &struct{}{}); err != nil {
		return err
	}
	ctx, a, id := r.Context(), actor(r), r.PathValue("id")
	h, err := s.hookHandle(r)
	if err != nil {
		return err
	}
	secret := hooks.NewSecret()
	var res engine.Result
	err = s.reconfigure(h, id, false, func() error {
		var err error
		res, err = s.Svc.Write(ctx, a, model.ScopeAdmin, idem(r), func(tx *engine.Tx) (any, error) {
			if err := tx.RotateHookSecret(id, secret); err != nil {
				return nil, err
			}
			return HookSecretRotated{Secret: secret}, nil
		})
		return err
	})
	if err != nil {
		return err
	}
	writeResult(w, 200, res)
	return nil
}

func (s *Server) deleteHook(w http.ResponseWriter, r *http.Request) error {
	if err := decode(r, &struct{}{}); err != nil {
		return err
	}
	ctx, a, id := r.Context(), actor(r), r.PathValue("id")
	h, err := s.hookHandle(r)
	if err != nil {
		return err
	}
	err = s.reconfigure(h, id, false, func() error {
		_, err := s.Svc.Write(ctx, a, model.ScopeAdmin, idem(r), func(tx *engine.Tx) (any, error) {
			return nil, tx.DeleteHook(id)
		})
		return err
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
