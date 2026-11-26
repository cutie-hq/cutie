// Package api exposes quick-ticket over HTTP. Service holds the
// transport-independent operations shared by the HTTP API and MCP.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/RoaringBitmap/roaring/v2"
	"github.com/brendanstennett/quick-ticket/internal/blob"
	"github.com/brendanstennett/quick-ticket/internal/control"
	"github.com/brendanstennett/quick-ticket/internal/engine"
	"github.com/brendanstennett/quick-ticket/internal/model"
	"github.com/brendanstennett/quick-ticket/internal/store"
	"github.com/brendanstennett/quick-ticket/internal/tenant"
	"github.com/brendanstennett/quick-ticket/internal/watch"
)

type Service struct {
	Ctl *control.Control
	Reg *tenant.Registry
	// Blobs holds attachment bytes, keyed by workspace id (T-13).
	Blobs blob.Store
}

func (s *Service) handle(ctx context.Context, a model.Actor, need model.Scope) (*tenant.Handle, error) {
	if !a.Can(need) {
		return nil, model.Forbidden("token scope %q cannot do this (needs %q)", a.Scope, need)
	}
	return s.Reg.Get(ctx, a.Workspace)
}

// Write runs fn as a durable command with optional idempotency key, as a
// member's write (see gate: a first write joins the workspace). A
// delete that orphaned stored objects (an attachment's, a ticket's
// attachments') has them deleted here, once it has committed.
func (s *Service) Write(ctx context.Context, a model.Actor, need model.Scope, idem string, fn func(tx *engine.Tx) (any, error)) (engine.Result, error) {
	h, err := s.handle(ctx, a, need)
	if err != nil {
		return engine.Result{}, err
	}
	res, err := h.Tenant.Do(ctx, a, idem, s.gate(a, fn))
	s.assigneeHint(err)
	if d, ok := res.Value.(*engine.DeleteResult); ok && err == nil && len(d.Objects) > 0 {
		s.deleteObjects(ctx, a.Workspace, d.Objects)
	}
	return res, err
}

// deleteObjects removes stored objects nothing references any more. It
// runs in the request, after the event that dropped the reference has
// committed and never in the Tenant writer: event first, delete second, so
// a crash in between leaves a stray object, never a dangling reference. A
// client hanging up doesn't stop it, and a failure only leaves a stray.
func (s *Service) deleteObjects(ctx context.Context, ws string, objects []string) {
	if s.Blobs == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	for _, o := range objects {
		if err := s.Blobs.Delete(ctx, ws, o); err != nil {
			slog.Warn("attachment object left in the blob store", "workspace", ws, "object", o, "err", err)
		}
	}
}

// Read runs fn under the workspace read lock.
func (s *Service) Read(ctx context.Context, a model.Actor, fn func(st *engine.State) (any, error)) (any, error) {
	h, err := s.handle(ctx, a, model.ScopeRead)
	if err != nil {
		return nil, err
	}
	var out any
	err = h.Tenant.Read(func(st *engine.State) error {
		var err error
		out, err = fn(st)
		return err
	})
	return out, err
}

// Get renders the ticket id names, loading comments from the store when
// requested.
func (s *Service) Get(ctx context.Context, a model.Actor, id string, f engine.Fields) (*engine.View, error) {
	h, err := s.handle(ctx, a, model.ScopeRead)
	if err != nil {
		return nil, err
	}
	var v engine.View
	var n uint32
	if err := h.Tenant.Read(func(st *engine.State) error {
		var err error
		if n, err = st.Resolve(id); err != nil {
			return err
		}
		v, err = st.Get(n, f)
		return err
	}); err != nil {
		return nil, err
	}
	if f&engine.FComments != 0 {
		if v.Comments, err = h.DB.Comments(ctx, n, 0); err != nil {
			return nil, err
		}
	}
	return &v, nil
}

// QueryParams is engine.Query plus full-text search.
type QueryParams struct {
	engine.Query
	Text string
	// Match is how Text's words must match: store.MatchAuto (every word,
	// then partial matches; see store.SearchWith), MatchAll or MatchAny.
	Match string
}

// Query runs q. With text and no explicit order, hits come best first
// (order relevance); with an order, they come in that order unranked.
func (s *Service) Query(ctx context.Context, a model.Actor, q *QueryParams) (*engine.QueryResult, error) {
	h, err := s.handle(ctx, a, model.ScopeRead)
	if err != nil {
		return nil, err
	}
	if q.Assignee == "me" {
		q.Assignee = a.Name
	}
	if q.Reporter == "me" {
		q.Reporter = a.Name
	}
	anyWord := false
	if strings.TrimSpace(q.Text) != "" {
		rank := q.Order == "" || q.Order == "relevance"
		var r *store.SearchResult
		if r, err = h.DB.SearchWith(ctx, q.Text, store.SearchOpts{Match: q.Match, Rank: rank}); err != nil {
			// A bad filter (unknown status, ...) outranks too_broad:
			// refining the search wouldn't fix it.
			var me *model.Error
			if errors.As(err, &me) && me.Code == model.CodeTooBroad {
				q.Within, q.Ranked = roaring.New(), []uint32{} // Ranked: order=relevance is valid here
				if verr := h.Tenant.Read(func(st *engine.State) error {
					_, e := st.Run(&q.Query)
					return e
				}); verr != nil {
					return nil, verr
				}
			}
			return nil, err
		}
		q.Within, anyWord = r.Hits, r.Any
		if rank {
			q.Order, q.Ranked, q.Full = "relevance", r.Ranked, r.Full
		}
	}
	var res *engine.QueryResult
	err = h.Tenant.Read(func(st *engine.State) error {
		var err error
		res, err = st.Run(&q.Query)
		return err
	})
	if res != nil && anyWord {
		if q.Full != nil && res.EveryWord == res.Total {
			res.EveryWord = 0 // the filters kept no partial match
		} else {
			res.Match = store.MatchAny
		}
	}
	return res, err
}

func (s *Service) Comments(ctx context.Context, a model.Actor, id string) ([]model.Comment, error) {
	h, err := s.handle(ctx, a, model.ScopeRead)
	if err != nil {
		return nil, err
	}
	var n uint32
	if err := h.Tenant.Read(func(st *engine.State) error {
		var err error
		n, err = st.Resolve(id)
		return err
	}); err != nil {
		return nil, err
	}
	cs, err := h.DB.Comments(ctx, n, 0)
	if cs == nil {
		cs = []model.Comment{}
	}
	return cs, err
}

// Changes is the long-poll / watch payload.
type Changes struct {
	Events []model.Event `json:"events"`
	Cursor uint64        `json:"cursor"`
	// CursorTS is the timestamp of the event at Cursor. Send it back as
	// since_ts so the server can tell whether the cursor still belongs to
	// its history (see CheckCursor).
	CursorTS *time.Time `json:"cursor_ts,omitempty"`
	More     bool       `json:"more,omitempty"`
}

// CheckCursor rejects a cursor that is not part of this workspace's
// history with CodeCursorReset: one ahead of the log, or (when at is
// known) one whose event has a different timestamp. Both happen when the
// server is restored from a backup or loses commits under --sync normal;
// without the check the client would silently skip or misapply events.
func CheckCursor(ctx context.Context, h *watch.Hub, since uint64, at time.Time) error {
	if since == 0 {
		return nil
	}
	reset := func(why string) error {
		return model.Errf(model.CodeCursorReset, "cursor %d %s", since, why).
			WithHint("the server's history changed (restored from backup?); discard local state and resync from cursor 0")
	}
	if last := h.Last(); since > last {
		return reset(fmt.Sprintf("is ahead of the server's log (last %d)", last))
	}
	if at.IsZero() {
		return nil
	}
	e, ok, err := h.EventAt(ctx, since)
	if err != nil {
		return err
	}
	if !ok || !e.TS.Equal(at) {
		return reset("refers to a different event than the one you saw")
	}
	return nil
}

const MaxWait = 60 * time.Second

// WatchFilter builds a watch filter from types=, ids=, project= and
// exclude_actors= (each repeatable or a comma list; me is the caller). Ids
// are canonicalised against the workspace (a bare number needs a single
// project) but needn't exist yet; the project must.
func (s *Service) WatchFilter(ctx context.Context, a model.Actor, v map[string][]string) (*watch.Filter, error) {
	f := &watch.Filter{}
	for _, name := range list(v["exclude_actors"]) {
		if name == "me" {
			name = a.Name
		}
		if f.NotActors == nil {
			f.NotActors = map[string]bool{}
		}
		f.NotActors[name] = true
	}
	for _, t := range list(v["types"]) {
		if f.Types == nil {
			f.Types = map[string]bool{}
		}
		f.Types[t] = true
	}
	ids, projects := list(v["ids"]), list(v["project"])
	if len(projects) > 1 {
		return nil, model.Invalid("one project per filter")
	}
	if len(ids) == 0 && len(projects) == 0 {
		return f, nil
	}
	_, err := s.Read(ctx, a, func(st *engine.State) (any, error) {
		for _, raw := range ids {
			id, err := st.CanonicalID(raw)
			if err != nil {
				return nil, err
			}
			if f.IDs == nil {
				f.IDs = map[string]bool{}
			}
			f.IDs[id] = true
		}
		if len(projects) == 1 {
			p, err := st.ProjectPrefix(projects[0])
			if err != nil {
				return nil, err
			}
			f.Project = p
		}
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	return f, nil
}

// Changes returns committed events after since that match f, waiting up to
// wait for at least one. since=nil returns just the current cursor.
// sinceTS (optional) is the cursor_ts the caller got with since.
func (s *Service) Changes(ctx context.Context, a model.Actor, since *uint64, sinceTS time.Time, wait time.Duration, f *watch.Filter, limit int) (out *Changes, err error) {
	h, err := s.handle(ctx, a, model.ScopeRead)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	var lastTS time.Time // timestamp of the event at out.Cursor, if known
	defer func() {
		if out == nil || out.Cursor == 0 {
			return
		}
		if lastTS.IsZero() {
			if e, ok, _ := h.Hub.EventAt(ctx, out.Cursor); ok {
				lastTS = e.TS
			}
		}
		if !lastTS.IsZero() {
			t := lastTS.UTC()
			out.CursorTS = &t
		}
	}()
	out = &Changes{Events: []model.Event{}, Cursor: h.Hub.Last()}
	if since == nil {
		return out, nil
	}
	if err := CheckCursor(ctx, h.Hub, *since, sinceTS); err != nil {
		return nil, err
	}
	lastTS = sinceTS
	cursor := *since
	wait = min(max(wait, 0), MaxWait)
	deadline := time.Now().Add(wait)
	for {
		evs, err := h.Hub.Since(ctx, cursor, limit)
		if err != nil {
			return nil, err
		}
		for i := range evs {
			if f.Match(&evs[i]) {
				out.Events = append(out.Events, evs[i])
			}
		}
		if len(evs) > 0 {
			cursor = evs[len(evs)-1].Seq
			lastTS = evs[len(evs)-1].TS
		}
		out.Cursor = max(cursor, *since)
		if len(evs) == limit {
			out.More = true
			return out, nil
		}
		if len(out.Events) > 0 || time.Now().After(deadline) {
			return out, nil
		}
		wctx, cancel := context.WithDeadline(ctx, deadline)
		err = h.Hub.Wait(wctx, cursor)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return out, nil // wait elapsed
		}
	}
}

// Me describes the caller.
type Me struct {
	Principal string `json:"principal"`
	Workspace string `json:"workspace"`
	Scope     string `json:"scope" enum:"read,write,admin"`
}

func (s *Service) Me(a model.Actor) Me {
	return Me{Principal: a.Name, Workspace: a.Workspace, Scope: a.Scope.String()}
}

// Vocabulary is the workspace's projects, statuses, labels and settings: what
// an agent needs to use the API correctly.
type Vocabulary struct {
	Projects []engine.ProjectView `json:"projects"`
	Statuses []model.Status       `json:"statuses"`
	Labels   []engine.LabelInfo   `json:"labels"`
	Settings engine.SettingsView  `json:"settings"`
	Members  []string             `json:"members,omitempty" jsonschema:"current members' principals: who can be assigned"`
}

func (s *Service) Vocabulary(ctx context.Context, a model.Actor) (*Vocabulary, error) {
	v, err := s.Read(ctx, a, func(st *engine.State) (any, error) {
		return &Vocabulary{Projects: st.Projects(), Statuses: st.Statuses(), Labels: st.Labels(), Settings: st.Settings(), Members: st.MemberNames()}, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*Vocabulary), nil
}

// ResultJSON returns the JSON body for a command result (replay-aware).
func ResultJSON(r engine.Result) ([]byte, error) {
	if r.Replay != nil {
		return r.Replay, nil
	}
	return json.Marshal(r.Value)
}

// History is a page of one ticket's events.
type History struct {
	Events     []model.Event `json:"events"`
	NextCursor uint64        `json:"next_cursor,omitempty"`
}

// History returns a ticket's events after the given cursor, oldest first.
func (s *Service) History(ctx context.Context, a model.Actor, id string, after uint64, limit int) (*History, error) {
	h, err := s.handle(ctx, a, model.ScopeRead)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	// Resolve first: a deleted ticket's id no longer names a number.
	var n uint32
	if err := h.Tenant.Read(func(st *engine.State) error {
		var err error
		n, err = st.Resolve(id)
		return err
	}); err != nil {
		return nil, err
	}
	evs, err := h.DB.TicketEvents(ctx, n, after, limit+1)
	if err != nil {
		return nil, err
	}
	out := &History{Events: evs}
	if len(evs) > limit {
		out.Events = evs[:limit]
		out.NextCursor = evs[limit-1].Seq
	}
	// A deleted comment's body is dropped from the history (its
	// comment.deleted event stays); the change feed still carries it.
	if err := h.Tenant.Read(func(st *engine.State) error {
		if !st.Exists(n) {
			return model.NotFound("ticket %s not found", id)
		}
		kept := out.Events[:0:0]
		for _, ev := range out.Events {
			if ev.Type == model.EvCommentAdded {
				var p struct {
					Comment uint64 `json:"comment"`
				}
				if json.Unmarshal(ev.Payload, &p) == nil && !st.CommentLive(n, p.Comment) {
					continue
				}
			}
			kept = append(kept, ev)
		}
		out.Events = kept
		return nil
	}); err != nil {
		return nil, err
	}
	if out.Events == nil {
		out.Events = []model.Event{}
	}
	return out, nil
}

// Stats summarises the workspace.
func (s *Service) Stats(ctx context.Context, a model.Actor) (engine.Stats, error) {
	v, err := s.Read(ctx, a, func(st *engine.State) (any, error) { return st.Stats(), nil })
	if err != nil {
		return engine.Stats{}, err
	}
	return v.(engine.Stats), nil
}

// Labels returns the known labels with counts, kept when they match any of
// in (all when in is empty) and dropped when they match any of notIn. Each
// entry is a pattern or a comma list of them (engine.ParseLabelPatterns).
func (s *Service) Labels(ctx context.Context, a model.Actor, in, notIn []string) ([]engine.LabelInfo, error) {
	inP, err := engine.ParseLabelPatterns(in)
	if err != nil {
		return nil, err
	}
	notP, err := engine.ParseLabelPatterns(notIn)
	if err != nil {
		return nil, err
	}
	// Labels() is a copy: filter it after the read lock is released, so the
	// client-sized pattern work never holds up the writer.
	v, err := s.Read(ctx, a, func(st *engine.State) (any, error) { return st.Labels(), nil })
	if err != nil {
		return nil, err
	}
	return engine.FilterLabels(v.([]engine.LabelInfo), inP, notP), nil
}
