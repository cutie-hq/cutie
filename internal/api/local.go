package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/brendanstennett/quick-ticket/internal/control"
	"github.com/brendanstennett/quick-ticket/internal/model"
)

// AsHeader names the actor of a request on a local daemon's socket (the
// lease holder, comment author and event actor). Only LocalHandler reads it.
const AsHeader = "X-QT-As"

type localKeyT struct{}

var localKey localKeyT

// LocalHandler serves the API on a local daemon's Unix socket (`qt init`
// boards): no token, and every request acts with admin scope in workspace
// ws, named by its X-QT-As header (fallback when it is absent).
//
// The socket's file mode is the only boundary, so this handler must never
// be given to a TCP listener. Handler() never reads X-QT-As: the actor
// comes from a context value only this wrapper sets, which no request can
// forge.
func (s *Server) LocalHandler(ws, fallback string) http.Handler {
	h := s.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimSpace(r.Header.Get(AsHeader))
		if name == "" {
			name = fallback
		}
		if err := control.ValidPrincipal(name); err != nil {
			writeErr(w, model.Invalid("%s %q: use 1-64 of a-z 0-9 - _ ., not me, - or system", AsHeader, name).WithHint("qt --as <name> or QT_AS"))
			return
		}
		a := model.Actor{Workspace: ws, Name: name, Scope: model.ScopeAdmin}
		r = r.WithContext(context.WithValue(r.Context(), localKey, a))
		// The MCP SDK binds sessions through its bearer middleware, which
		// wants a token to be present; the socket's actor is already set.
		r.Header.Set("Authorization", "Bearer local")
		h.ServeHTTP(w, r)
	})
}

// localActor is the actor LocalHandler resolved for this request, if any.
func localActor(r *http.Request) (model.Actor, bool) {
	a, ok := r.Context().Value(localKey).(model.Actor)
	return a, ok
}

// errNoControl answers token and session routes on a local board, which
// has no control database.
var errNoControl = model.Invalid("a local board has no tokens or sessions").WithHint("it is reached through its socket by `qt`; tokens belong to `qt serve`")

// ctl returns the control database, or errNoControl on a local board.
func (s *Server) ctl() (*control.Control, error) {
	if s.Svc.Ctl == nil {
		return nil, errNoControl
	}
	return s.Svc.Ctl, nil
}
