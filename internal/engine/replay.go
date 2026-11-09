package engine

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

// Replayer rebuilds state purely from the event log, starting from the
// default snapshot every workspace is seeded with. It is the proof that
// events are a complete source of truth (and the recovery path if
// projections are ever lost).
type Replayer struct {
	s        *State
	Comments []model.Comment
}

func NewReplayer() *Replayer { return &Replayer{s: NewState(NewSnapshot())} }

// State returns the replayed state.
func (r *Replayer) State() *State { return r.s }

type evPayload struct {
	Title     *string         `json:"title"`
	Body      *string         `json:"body"`
	StatusID  *uint16         `json:"status_id"`
	Assignee  *string         `json:"assignee"`
	Priority  *uint8          `json:"priority"`
	Labels    *[]string       `json:"labels"`
	Parent    *string         `json:"parent"`
	DependsOn *[]string       `json:"depends_on"`
	Links     *[]LinkView     `json:"links"`
	Meta      json.RawMessage `json:"meta"` // "null" = cleared, absent = unchanged
	Version   uint64          `json:"version"`

	Holder    string    `json:"holder"`
	ExpiresAt time.Time `json:"expires_at"`

	Comment uint64 `json:"comment"`

	Statuses      []model.Status `json:"statuses"`
	StrictLabels  *bool          `json:"strict_labels"`
	ReadyStatusID *uint16        `json:"ready_status_id"`
}

// Apply folds one event into the state.
func (r *Replayer) Apply(e model.Event) error {
	s := r.s
	var p evPayload
	if len(e.Payload) > 0 {
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			return fmt.Errorf("event %d: %w", e.Seq, err)
		}
	}
	if e.Seq != s.seq+1 {
		return fmt.Errorf("event %d: expected seq %d (gap in log)", e.Seq, s.seq+1)
	}
	s.seq = e.Seq
	n := e.Ticket
	switch e.Type {
	case model.EvTicketCreated:
		t := &model.Ticket{N: n, CreatedSeq: e.Seq, CreatedAt: e.TS}
		if err := r.patch(t, &p, e.TS); err != nil {
			return fmt.Errorf("event %d: %w", e.Seq, err)
		}
		s.replace(nil, t)
	case model.EvTicketUpdated:
		old := s.ticket(n)
		if old == nil {
			return fmt.Errorf("event %d: update of missing ticket %d", e.Seq, n)
		}
		t := old.Clone()
		if err := r.patch(t, &p, e.TS); err != nil {
			return fmt.Errorf("event %d: %w", e.Seq, err)
		}
		s.replace(old, t)
	case model.EvLeaseAcquired:
		// The op stamps acquired/renewed with the instant it emits as the
		// event's ts, so the payload need not carry them.
		l := &model.Lease{Holder: p.Holder, AcquiredAt: e.TS, RenewedAt: e.TS, ExpiresAt: p.ExpiresAt}
		if p.StatusID != nil {
			l.StatusID = *p.StatusID
		}
		s.leases[n] = l
		s.leased.Add(n)
	case model.EvLeaseRenewed:
		if l := s.leases[n]; l != nil {
			nl := *l
			nl.RenewedAt = e.TS
			nl.ExpiresAt = p.ExpiresAt
			s.leases[n] = &nl
		}
	case model.EvLeaseReleased, model.EvLeaseExpired:
		delete(s.leases, n)
		s.leased.Remove(n)
	case model.EvCommentAdded:
		var body struct {
			Body string `json:"body"`
		}
		_ = json.Unmarshal(e.Payload, &body)
		r.Comments = append(r.Comments, model.Comment{ID: p.Comment, N: n, Author: e.Actor, Body: body.Body, Seq: e.Seq, CreatedAt: e.TS})
		s.nextComment = p.Comment + 1
	case model.EvStatusesSet:
		s.setStatuses(p.Statuses)
		s.rebuildIndexes()
	case model.EvLabelsCreated:
		var body struct {
			Labels []string `json:"labels"`
		}
		_ = json.Unmarshal(e.Payload, &body)
		for _, l := range body.Labels {
			s.internLabel(l)
		}
	case model.EvSettingsUpdated:
		if p.StrictLabels != nil {
			s.settings.StrictLabels = *p.StrictLabels
		}
		if p.ReadyStatusID != nil {
			s.settings.ReadyStatusID = *p.ReadyStatusID
		}
	default:
		return fmt.Errorf("event %d: unknown type %q", e.Seq, e.Type)
	}
	return nil
}

func (r *Replayer) patch(t *model.Ticket, p *evPayload, ts time.Time) error {
	s := r.s
	if p.Title != nil {
		t.Title = *p.Title
	}
	if p.Body != nil {
		t.Body = *p.Body
	}
	if p.StatusID != nil {
		t.StatusID = *p.StatusID
	}
	if p.Assignee != nil {
		t.Assignee = *p.Assignee
	}
	if p.Priority != nil {
		t.Priority = *p.Priority
	}
	if p.Labels != nil {
		t.Labels = nil
		for _, l := range *p.Labels {
			t.Labels = append(t.Labels, s.internLabel(l))
		}
		t.Labels = sortedUnique(t.Labels)
	}
	if p.Parent != nil {
		t.Parent = 0
		if *p.Parent != "" {
			v, err := model.ParseID(*p.Parent)
			if err != nil {
				return err
			}
			t.Parent = v
		}
	}
	if p.DependsOn != nil {
		t.DependsOn = nil
		for _, d := range *p.DependsOn {
			v, err := model.ParseID(d)
			if err != nil {
				return err
			}
			t.DependsOn = append(t.DependsOn, v)
		}
	}
	if p.Links != nil {
		t.Links = nil
		for _, l := range *p.Links {
			v, err := model.ParseID(l.Target)
			if err != nil {
				return err
			}
			t.Links = append(t.Links, model.Link{Type: l.Type, Target: v})
		}
	}
	if len(p.Meta) > 0 {
		if string(p.Meta) == "null" {
			t.Meta = nil
		} else {
			t.Meta = append(json.RawMessage(nil), p.Meta...)
		}
	}
	t.Version = p.Version
	t.UpdatedSeq = s.seq
	t.UpdatedAt = ts
	return nil
}
