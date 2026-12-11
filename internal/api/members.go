package api

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/model"
	"github.com/cutie-hq/cutie/internal/tenant"
)

// Workspace membership (T-129). The event log is its source of truth; the
// control DB holds credentials and follows it. Joining writes the event
// before the credential, leaving removes credentials before the event, so
// an interruption can only leave a member without credentials: harmless,
// and finished by retrying.

// gate runs fn as a member's write. A principal that has never been a
// member joins in the same commit (member.added before fn's events): its
// credential, or the local socket, already vouches for it. A former member
// is refused: membership ends only by removal and returns only by an
// explicit re-add, so a write authenticated just before a removal can't
// slip in after it and silently re-add them.
func (s *Service) gate(a model.Actor, fn func(tx *engine.Tx) (any, error)) func(tx *engine.Tx) (any, error) {
	return func(tx *engine.Tx) (any, error) {
		switch tx.Membership(a.Name) {
		case engine.NeverMember:
			tx.AddMember(a.Name)
		case engine.FormerMember:
			return nil, s.formerErr(a.Name)
		}
		return fn(tx)
	}
}

func (s *Service) formerErr(p string) *model.Error {
	err := model.Forbidden("%s was removed from this workspace", p)
	if s.Ctl == nil {
		return err.WithHint("another member re-adds them: `qt member add " + p + " --as <a current member>`")
	}
	return err.WithHint("an admin re-adds them: `qt member add " + p + "` (POST /v1/members)")
}

// assigneeHint finishes an unknown_assignee error's hint with how a
// teammate who hasn't acted yet becomes a member here.
func (s *Service) assigneeHint(err error) {
	var me *model.Error
	if !errors.As(err, &me) || me.Code != model.CodeUnknownAssignee {
		return
	}
	name, _ := me.Extra["assignee"].(string)
	add := "an admin adds them: `qt member add " + name + "` (POST /v1/members)"
	if s.Ctl == nil {
		add = "`qt member add " + name + "` declares a teammate who hasn't acted yet"
	}
	me.Hint += "; " + add
}

// join makes p a current member as admin a, before any credential for p is
// written. A former member is re-added only with readd; otherwise the
// principal is refused, so a new person never inherits an old one's
// history.
func (s *Service) join(ctx context.Context, a model.Actor, p string, readd bool) error {
	if err := control.ValidPrincipal(p); err != nil {
		return err
	}
	_, err := s.Write(ctx, a, model.ScopeAdmin, "", func(tx *engine.Tx) (any, error) {
		if !readd && tx.Membership(p) == engine.FormerMember {
			return nil, model.Invalid("%s is a former member of this workspace", p).
				WithHint("to bring the same person back, an admin runs `qt member add " + p + "` first; otherwise pick another principal name")
		}
		tx.AddMember(p)
		return nil, nil
	})
	return err
}

// RemoveMember ends p's membership as admin a (through the credential by
// names, for the audit log): credentials first (invite,
// sessions, every token acting as p or owned by p), then member.removed,
// which hands p's open tickets to the member to ("" unassigns them) and
// releases p's leases. A service principal left with no credential by it
// (p minted its token) leaves in the same commit, unassigned. Running it
// again finishes an interrupted removal.
func (s *Service) RemoveMember(ctx context.Context, a model.Actor, by control.By, p, to string) (*engine.RemoveResult, error) {
	if !a.Can(model.ScopeAdmin) {
		return nil, model.Forbidden("removing a member needs admin scope")
	}
	if p == a.Name {
		return nil, model.Forbidden("you can't remove yourself").WithHint("another admin removes you")
	}
	// A bad target is refused before any credential goes; the writer checks
	// it again.
	target, err := s.Read(ctx, a, func(st *engine.State) (any, error) { return st.TransferTarget(to, a.Name, p) })
	if err != nil {
		return nil, err
	}
	changed := false
	var before []string
	if s.Ctl != nil {
		if before, err = s.Ctl.CredentialedPrincipals(a.Workspace); err != nil {
			return nil, err
		}
		// So is one whose last credential goes with p's (a service
		// principal p minted the only token of): the sweep below would
		// remove it in the same commit, unassigning what it was handed.
		if t := target.(string); t != "" && t != a.Name && slices.Contains(before, t) {
			after, err := s.Ctl.CredentialedAfterRemoving(a.Workspace, p)
			if err != nil {
				return nil, err
			}
			if !slices.Contains(after, t) {
				return nil, model.Errf(model.CodeUnknownAssignee, "%s has no credential left once %s is removed, so it leaves too", t, p).
					With("assignee", t).WithHint("transfer to another member, or leave the target out to unassign")
			}
		}
		admins, err := s.Ctl.AdminPrincipals(a.Workspace, p)
		if err != nil {
			return nil, err
		}
		if len(admins) == 0 {
			return nil, model.Forbidden("removing %s would leave no admin in this workspace", p).
				WithHint("make someone else an admin first; `qt admin token add <workspace> <name> --scope admin` on the server always restores access")
		}
		if changed, err = s.Ctl.RemoveMember(by, a.Workspace, p); err != nil {
			return nil, err
		}
	}
	res, err := s.Write(ctx, a, model.ScopeAdmin, "", func(tx *engine.Tx) (any, error) {
		if tx.Membership(p) == engine.NeverMember {
			if !changed {
				return nil, model.NotFound("no member %q in this workspace", p).WithHint("GET /v1/people lists members")
			}
			// p held credentials the log hadn't caught up with (a token from
			// `qt admin token add` that never wrote): a member all the same,
			// so it leaves like one, unassigned and former.
			tx.AddMember(p)
		}
		// The service principals p's credentials took with them leave
		// first, so a target among them (it raced the check above) is
		// refused rather than handed p's tickets and then unassigned.
		if err := s.dropUncredentialed(tx, a, slices.DeleteFunc(slices.Clone(before), func(x string) bool { return x == p })); err != nil {
			return nil, err
		}
		return tx.RemoveMember(p, to)
	})
	if err != nil {
		return nil, err
	}
	return res.Value.(*engine.RemoveResult), nil
}

// A service principal exists only through its credentials (design.md §12,
// T-162): it joins on its first write and leaves when a revoke takes its
// last one. RevokeSweep runs revoke as a, then removes, unassigned, every
// principal the revoke left with no credential (no invite, live token or CI
// policy), except a: revoking your own token only revokes it. People hold
// an invite, so they never qualify. A revoke that leaves everyone a
// credential writes nothing to the workspace.
func (s *Service) RevokeSweep(ctx context.Context, a model.Actor, revoke func() error) error {
	before, err := s.Ctl.CredentialedPrincipals(a.Workspace)
	if err != nil {
		return err
	}
	if err := revoke(); err != nil {
		return err
	}
	gone, err := s.Ctl.Uncredentialed(a.Workspace, before)
	if err != nil {
		return err
	}
	if len(gone) == 0 || len(gone) == 1 && gone[0] == a.Name {
		return nil
	}
	// The revoke was the authorization; a non-admin's can only leave
	// themselves with none.
	_, err = s.Write(ctx, a, model.ScopeRead, "", func(tx *engine.Tx) (any, error) {
		return nil, s.dropUncredentialed(tx, a, gone)
	})
	return err
}

// dropUncredentialed removes, in tx, the members among candidates
// that hold no credential, except a. It reads the control DB inside the
// writer, as ReconcileMembers does, so a token minted for one of them in
// the meantime keeps it.
func (s *Service) dropUncredentialed(tx *engine.Tx, a model.Actor, candidates []string) error {
	if s.Ctl == nil {
		return nil
	}
	gone, err := s.Ctl.Uncredentialed(a.Workspace, candidates)
	if err != nil {
		return err
	}
	for _, p := range gone {
		if p == a.Name {
			continue
		}
		if _, err := tx.RemoveMember(p, ""); err != nil {
			return err
		}
	}
	return nil
}

// ReconcileMembers is the load-time membership sync (tenant.Options.OnLoad).
// Hosted: every principal with an invite or an unrevoked token that isn't
// a current member joins. The control DB is read inside the writer, so a
// removal (credentials first, then the event) can't interleave and be
// undone. Local boards have no credentials: a board that predates
// membership gets every principal that ever wrote, once.
func (s *Service) ReconcileMembers(ctx context.Context, h *tenant.Handle) error {
	if s.Ctl == nil {
		var has bool
		_ = h.Tenant.Read(func(st *engine.State) error { has = st.HasMembers(); return nil })
		if has {
			return nil
		}
		actors, err := h.DB.Actors(ctx)
		if err != nil || len(actors) == 0 {
			return err
		}
		_, err = h.Tenant.Do(ctx, engine.SystemActor, "", func(tx *engine.Tx) (any, error) {
			if tx.HasMembers() {
				return nil, nil
			}
			for _, p := range actors {
				tx.AddMember(p)
			}
			return nil, nil
		})
		return err
	}
	_, err := h.Tenant.Do(ctx, engine.SystemActor, "", func(tx *engine.Tx) (any, error) {
		ps, err := s.Ctl.CredentialedPrincipals(h.ID)
		if err != nil {
			return nil, err
		}
		for _, p := range ps {
			tx.AddMember(p)
		}
		return nil, nil
	})
	return err
}

// Person is a workspace member as the people directory shows it.
type Person struct {
	Principal string `json:"principal"`
	Name      string `json:"name,omitempty" jsonschema:"display name from their sign-in, when known"`
	Email     string `json:"email,omitempty" jsonschema:"from their invite, when they have one"`
	Former    bool   `json:"former,omitempty" jsonschema:"removed: still named on history, can't be newly assigned"`
}

type peopleResp struct {
	People []Person `json:"people"`
}

type peopleQuery struct {
	All bool `query:"all" jsonschema:"include former members"`
}

type removeReq struct {
	TransferTo string `json:"transfer_to,omitempty" jsonschema:"a current member who takes over their todo and active tickets; left out, those are unassigned"`
}

type memberReq struct {
	Principal string `json:"principal" jsonschema:"who joins: 1-64 of a-z 0-9 - _ ., not me, - or system"`
}

// People lists the workspace's members (with all, former ones too).
func (s *Service) People(ctx context.Context, a model.Actor, all bool) ([]Person, error) {
	v, err := s.Read(ctx, a, func(st *engine.State) (any, error) { return st.Members(all), nil })
	if err != nil {
		return nil, err
	}
	var ident map[string]control.Identity
	if s.Ctl != nil {
		ids, err := s.Ctl.Identities(a.Workspace)
		if err != nil {
			return nil, err
		}
		ident = make(map[string]control.Identity, len(ids))
		for _, id := range ids {
			ident[id.Principal] = id
		}
	}
	ms := v.([]engine.Member)
	out := make([]Person, len(ms))
	for i, m := range ms {
		id := ident[m.Principal]
		out[i] = Person{Principal: m.Principal, Name: id.Name, Email: id.Email, Former: !m.Current}
	}
	return out, nil
}

func (s *Server) listPeople(w http.ResponseWriter, r *http.Request) error {
	all, err := strconv.ParseBool(cmp.Or(r.URL.Query().Get("all"), "false"))
	if err != nil {
		return model.Invalid("all must be true or false")
	}
	ps, err := s.Svc.People(r.Context(), actor(r), all)
	if err != nil {
		return err
	}
	writeJSON(w, 200, peopleResp{People: ps})
	return nil
}

func (s *Server) addMember(w http.ResponseWriter, r *http.Request) error {
	var in memberReq
	if err := decode(r, &in); err != nil {
		return err
	}
	if err := s.Svc.join(r.Context(), actor(r), in.Principal, true); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) removeMember(w http.ResponseWriter, r *http.Request) error {
	var in removeReq
	if err := decode(r, &in); err != nil {
		return err
	}
	res, err := s.Svc.RemoveMember(r.Context(), actor(r), control.ByCredential(actor(r).Name, credential(r)), r.PathValue("principal"), in.TransferTo)
	if err != nil {
		return err
	}
	writeJSON(w, 200, res)
	return nil
}
