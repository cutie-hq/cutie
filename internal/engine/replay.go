package engine

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

// Replayer rebuilds state purely from the event log, starting from the
// default snapshot every workspace is seeded with. It is the proof that
// events are a complete source of truth (and the recovery path if
// projections are ever lost).
type Replayer struct {
	s        *State
	Comments []model.Comment
	// AssigneeViolations counts events that set an assignee who wasn't a
	// current member at that seq, once the workspace has any member.*
	// event (T-128); earlier events are grandfathered. Writes are refused
	// that, so `qt admin verify` treats any as a failure. FirstViolations
	// describes the first few.
	AssigneeViolations int
	FirstViolations    []string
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
	Agent     string    `json:"agent"`
	ExpiresAt time.Time `json:"expires_at"`

	Comment uint64 `json:"comment"`

	Attachment  uint64 `json:"attachment"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type"`
	SHA256      string `json:"sha256"`
	Object      string `json:"object"`

	Statuses      []model.Status `json:"statuses"`
	StrictLabels  *bool          `json:"strict_labels"`
	ReadyStatusID *uint16        `json:"ready_status_id"`

	ProjectID *uint16 `json:"id"`
	Name      *string `json:"name"`
	Prefix    *string `json:"prefix"`

	Principal string `json:"principal"`
	Avatar    *uint8 `json:"avatar"`
}

// attributed is who wrote a ticket or comment and when: the import's
// original author (payload key) and created_at when the event carries
// them, else the event's actor and time (every event before T-238).
func attributed(e model.Event, key string) (string, time.Time) {
	var a map[string]json.RawMessage
	_ = json.Unmarshal(e.Payload, &a)
	who, at := e.Actor, e.TS
	var name string
	if json.Unmarshal(a[key], &name) == nil && name != "" {
		who = name
	}
	var t time.Time
	if json.Unmarshal(a["created_at"], &t) == nil && !t.IsZero() {
		at = t
	}
	return who, at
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
	// The store's events carry the internal number; the change feed (as
	// qtchaos follows it) carries only the id, which resolves against the state so far.
	n := e.Ticket
	if n == 0 && e.ID != "" && e.Type != model.EvTicketCreated {
		v, err := s.Resolve(e.ID)
		if err != nil {
			return fmt.Errorf("event %d: %w", e.Seq, err)
		}
		n = v
	}
	if (e.Type == model.EvTicketCreated || e.Type == model.EvTicketUpdated) &&
		p.Assignee != nil && *p.Assignee != "" && s.HasMembers() && !s.IsMember(*p.Assignee) {
		r.AssigneeViolations++
		if len(r.FirstViolations) < 5 {
			r.FirstViolations = append(r.FirstViolations, fmt.Sprintf("seq %d: %s %s assigned %q, not a member", e.Seq, e.Type, e.ID, *p.Assignee))
		}
	}
	switch e.Type {
	case model.EvTicketCreated:
		prefix, num, err := model.SplitID(e.ID)
		if err != nil || prefix == "" {
			return fmt.Errorf("event %d: ticket.created with id %q", e.Seq, e.ID)
		}
		pid, ok := s.projectByPrefix[prefix]
		if !ok {
			return fmt.Errorf("event %d: %s names no project", e.Seq, e.ID)
		}
		if n == 0 {
			n = s.nextTicket
		}
		who, at := attributed(e, "reporter")
		t := &model.Ticket{N: n, Project: pid, Num: num, Reporter: who, CreatedSeq: e.Seq, CreatedAt: at}
		if err := r.patch(t, &p, e.TS); err != nil {
			return fmt.Errorf("event %d: %w", e.Seq, err)
		}
		s.replace(nil, t)
		s.nextTicket = max(s.nextTicket, n+1)
		np := *s.projects[pid]
		np.NextNum = max(np.NextNum, num+1)
		s.setProject(pid, &np)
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
	case model.EvTicketDeleted:
		old := s.ticket(n)
		if old == nil {
			return fmt.Errorf("event %d: delete of missing ticket %d", e.Seq, n)
		}
		delete(s.leases, n) // released by an earlier event; never left behind
		s.leased.Remove(n)
		s.replace(old, nil)
		r.dropComments(func(c model.Comment) bool { return c.N == n })
		s.setAttachments(n, nil)
	case model.EvLeaseAcquired:
		// The op stamps acquired/renewed with the instant it emits as the
		// event's ts, so the payload need not carry them.
		l := &model.Lease{Holder: p.Holder, Agent: p.Agent, AcquiredAt: e.TS, RenewedAt: e.TS, ExpiresAt: p.ExpiresAt}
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
			Body    string `json:"body"`
			Outcome string `json:"outcome"`
		}
		_ = json.Unmarshal(e.Payload, &body)
		who, at := attributed(e, "author")
		r.Comments = append(r.Comments, model.Comment{ID: p.Comment, N: n, Author: who, Agent: p.Agent, Body: body.Body, Outcome: body.Outcome, Seq: e.Seq, CreatedAt: at})
		s.nextComment = p.Comment + 1
		s.setCommentOwner(p.Comment, n, who)
		if body.Outcome != "" {
			s.addOutcome(p.Comment, p.Agent, body.Outcome, e.TS)
		}
	case model.EvCommentDeleted:
		r.dropComments(func(c model.Comment) bool { return c.ID == p.Comment })
	case model.EvAttachmentAdded:
		if s.ticket(n) == nil {
			return fmt.Errorf("event %d: attachment on missing ticket %d", e.Seq, n)
		}
		a := model.Attachment{ID: p.Attachment, Size: p.Size, ContentType: p.ContentType, SHA256: p.SHA256,
			Object: p.Object, Author: e.Actor, CreatedAt: e.TS}
		if p.Name != nil {
			a.Name = *p.Name
		}
		s.setAttachments(n, append(slices.Clip(s.attach[n]), a))
		s.nextAttach = max(s.nextAttach, p.Attachment+1)
	case model.EvAttachmentRemoved:
		cur := s.attach[n]
		if i := slices.IndexFunc(cur, func(a model.Attachment) bool { return a.ID == p.Attachment }); i >= 0 {
			s.setAttachments(n, slices.Concat(cur[:i], cur[i+1:]))
		}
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
	case model.EvProjectCreated:
		if p.ProjectID == nil || p.Prefix == nil || p.Name == nil {
			return fmt.Errorf("event %d: project.created needs id, prefix and name", e.Seq)
		}
		s.setProject(*p.ProjectID, &model.Project{ID: *p.ProjectID, Name: *p.Name, Prefix: *p.Prefix, NextNum: 1})
	case model.EvProjectUpdated:
		old := s.project(derefID(p.ProjectID))
		if old == nil {
			return fmt.Errorf("event %d: update of missing project %d", e.Seq, derefID(p.ProjectID))
		}
		np := *old
		if p.Name != nil {
			np.Name = *p.Name
		}
		if p.Prefix != nil {
			np.Prefix = *p.Prefix
		}
		s.setProject(np.ID, &np)
	case model.EvProjectDeleted:
		if s.project(derefID(p.ProjectID)) == nil {
			return fmt.Errorf("event %d: delete of missing project %d", e.Seq, derefID(p.ProjectID))
		}
		s.setProject(*p.ProjectID, nil)
	case model.EvSettingsUpdated:
		if p.StrictLabels != nil {
			s.settings.StrictLabels = *p.StrictLabels
		}
		if p.ReadyStatusID != nil {
			s.settings.ReadyStatusID = *p.ReadyStatusID
		}
	case model.EvMemberAdded, model.EvMemberRemoved:
		if p.Principal == "" {
			return fmt.Errorf("event %d: %s needs a principal", e.Seq, e.Type)
		}
		s.members[p.Principal] = e.Type == model.EvMemberAdded
	case model.EvAgentAdded:
		if p.Principal == "" || p.Avatar == nil || *p.Avatar >= Avatars {
			return fmt.Errorf("event %d: agent.added needs a principal and an avatar below %d", e.Seq, Avatars)
		}
		s.setAgent(AgentKey{p.Principal, p.Agent}, *p.Avatar, true)
	case model.EvHookCreated, model.EvHookUpdated, model.EvHookDeleted:
		return s.applyHook(&e)
	default:
		return fmt.Errorf("event %d: unknown type %q", e.Seq, e.Type)
	}
	return nil
}

func derefID(id *uint16) uint16 {
	if id == nil {
		return 0
	}
	return *id
}

// dropComments removes the comments matching drop (and their owner entries).
func (r *Replayer) dropComments(drop func(model.Comment) bool) {
	r.Comments = slices.DeleteFunc(r.Comments, func(c model.Comment) bool {
		if drop(c) {
			r.s.setCommentOwner(c.ID, 0, "")
			return true
		}
		return false
	})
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
			v, err := s.Resolve(*p.Parent)
			if err != nil {
				return err
			}
			t.Parent = v
		}
	}
	if p.DependsOn != nil {
		t.DependsOn = nil
		for _, d := range *p.DependsOn {
			v, err := s.Resolve(d)
			if err != nil {
				return err
			}
			t.DependsOn = append(t.DependsOn, v)
		}
	}
	if p.Links != nil {
		t.Links = nil
		for _, l := range *p.Links {
			if l.URL != "" {
				t.Links = append(t.Links, model.Link{Type: l.Type, URL: l.URL})
				continue
			}
			v, err := s.Resolve(l.Target)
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
