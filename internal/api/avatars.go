package api

import (
	"context"

	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/tenant"
)

// BackfillAvatars is the load-time avatar backfill (tenant.Options.OnLoad):
// every agent identity holding a lease but no avatar, from before avatars
// existed, gets one through agent.added (T-191). It writes only when one
// is missing.
func (s *Service) BackfillAvatars(ctx context.Context, h *tenant.Handle) error {
	var missing bool
	_ = h.Tenant.Read(func(st *engine.State) error { missing = len(st.MissingAvatars()) > 0; return nil })
	if !missing {
		return nil
	}
	_, err := h.Tenant.Do(ctx, engine.SystemActor, "", func(tx *engine.Tx) (any, error) {
		tx.BackfillAvatars()
		return nil, nil
	})
	return err
}
