package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cutie-hq/cutie/internal/model"
)

// Limits.
const (
	MaxTitle   = 500
	MaxBody    = 512 << 10 // new writes only: replay accepts older, larger bodies
	MaxMeta    = 64 << 10
	MaxComment = 64 << 10
	// MaxAttachmentName bounds a file name; MaxAttachments bounds one
	// ticket's attachments (metadata is held in memory).
	MaxAttachmentName = 255
	MaxAttachments    = 1000
	MaxLabel          = 64
	MaxLabels         = 32
	MaxDeps           = 256
	MaxLinks          = 256
	MaxURL            = 2048
	MaxBatchOps       = 500
	// MaxNum caps an explicit create num. The number index is dense (4
	// bytes per number, gaps included), so the cap bounds it to ~40 MB a
	// project; real sources (GitHub, Jira, Linear) number far lower.
	MaxNum          = 10_000_000
	DefaultLeaseTTL = 5 * time.Minute
	MinLeaseTTL     = 5 * time.Second
	MaxLeaseTTL     = time.Hour
	// MaxPrincipal is the longest principal (control.ValidName); a longer
	// assignee can't name a member.
	MaxPrincipal = 64
)

// --- inputs ---------------------------------------------------------------

type CreateInput struct {
	Ref       string          `json:"ref,omitempty" jsonschema:"batch only: a temp id like $a that later ops can use"`
	Project   string          `json:"project,omitempty" jsonschema:"project prefix, e.g. AUTH; required when the workspace has several projects"`
	Title     string          `json:"title"`
	Body      string          `json:"body,omitempty"`
	Status    string          `json:"status,omitempty"`
	Assignee  string          `json:"assignee,omitempty" jsonschema:"me, - (unassigned) or a member's principal"`
	Priority  *int            `json:"priority,omitempty" enum:"0,1,2,3" jsonschema:"0 is most urgent (default 2)"`
	Labels    []string        `json:"labels,omitempty"`
	Parent    string          `json:"parent,omitempty"`
	DependsOn []string        `json:"depends_on,omitempty"`
	Links     []LinkView      `json:"links,omitempty"`
	Meta      json.RawMessage `json:"meta,omitempty"`
	Num       *uint32         `json:"num,omitempty" jsonschema:"admin only, for imports: this ticket's number, at least the project's next; the next becomes num+1"`
	Reporter  string          `json:"reporter,omitempty" jsonschema:"admin only, for imports: the original reporter (default: you); need not be a member"`
	CreatedAt *time.Time      `json:"created_at,omitempty" jsonschema:"admin only, for imports: the original creation time (default: now); not in the future"`
}

type UpdateInput struct {
	IfVersion    *uint64         `json:"if_version,omitempty" jsonschema:"compare-and-set: fail with version_conflict unless the ticket is at this version"`
	Title        *string         `json:"title,omitempty"`
	Body         *string         `json:"body,omitempty"`
	Status       *string         `json:"status,omitempty"`
	Assignee     *string         `json:"assignee,omitempty" jsonschema:"me, a member's principal, or - or empty to unassign"`
	Priority     *int            `json:"priority,omitempty" enum:"0,1,2,3"`
	Labels       *[]string       `json:"labels,omitempty"`
	AddLabels    []string        `json:"add_labels,omitempty"`
	RemoveLabels []string        `json:"remove_labels,omitempty"`
	Parent       *string         `json:"parent,omitempty"`
	DependsOn    *[]string       `json:"depends_on,omitempty"`
	AddDeps      []string        `json:"add_depends_on,omitempty"`
	RemoveDeps   []string        `json:"remove_depends_on,omitempty"`
	Links        *[]LinkView     `json:"links,omitempty" jsonschema:"replaces all links"`
	AddLinks     []LinkView      `json:"add_links,omitempty" jsonschema:"links to add; one already there is a no-op"`
	RemoveLinks  []LinkView      `json:"remove_links,omitempty" jsonschema:"links to remove, matched by type and id or url"`
	Meta         json.RawMessage `json:"meta,omitempty" jsonschema:"replaces meta; null clears"` // "null" clears
}

type ClaimInput struct {
	Project  string        `json:"project,omitempty" jsonschema:"only this project's tickets (prefix, e.g. AUTH); default: the whole workspace"`
	Status   string        `json:"status,omitempty" jsonschema:"status queue to claim from (default: the ready status)"`
	Labels   []string      `json:"labels,omitempty" jsonschema:"all must match; key:* matches any value"`
	Assignee string        `json:"assignee,omitempty" jsonschema:"comma list of me, - (unassigned) and principal names; any matches, e.g. me,-"`
	Parent   string        `json:"parent,omitempty"`
	TTL      time.Duration `json:"-"`
}

// ClaimIDsInput hand-picks tickets for ClaimIDs.
type ClaimIDsInput struct {
	IDs []string      `json:"ids" jsonschema:"the tickets to lease, all or none (at most 100)"`
	TTL time.Duration `json:"-"`
}

// MaxClaimIDs bounds a hand-picked claim.
const MaxClaimIDs = 100

// --- results --------------------------------------------------------------

type WriteResult struct {
	ID        string         `json:"id"`
	Version   uint64         `json:"version"`
	Changed   map[string]any `json:"changed,omitempty" jsonschema:"fields this write changed, with the values the server derived or normalised; title, body and meta are stored as sent and appear as true"`
	Unblocked []string       `json:"unblocked,omitempty"`
	Lease     *LeaseView     `json:"lease,omitempty" jsonschema:"advance with hold: the lease you kept, in the new status"`
}

type ClaimResult struct {
	Ticket *View `json:"ticket"`
}

// ClaimIDsResult is either every named ticket, leased, or why some can't be
// (and then nothing was leased).
type ClaimIDsResult struct {
	Tickets []View            `json:"tickets,omitempty" jsonschema:"every named ticket, now leased, in the order named"`
	Why     map[string]string `json:"why,omitempty" jsonschema:"set when any named ticket can't be claimed: the reason for each that can't; nothing was leased"`
}

type LeaseResult struct {
	ID        string    `json:"id"`
	Holder    string    `json:"holder"`
	ExpiresAt time.Time `json:"expires_at"`
}

type CommentResult struct {
	ID      string `json:"id"`
	Comment uint64 `json:"comment"`
}

// AttachResult names the attachment an upload created.
type AttachResult struct {
	ID         string `json:"id"`
	Attachment uint64 `json:"attachment"`
}

// DeleteResult confirms a ticket (or, with Comment or Attachment set, a
// comment or attachment) is gone.
type DeleteResult struct {
	ID         string `json:"id"`
	Comment    uint64 `json:"comment,omitempty"`
	Attachment uint64 `json:"attachment,omitempty"`
	Deleted    bool   `json:"deleted"`
	// Objects are the blob store objects the delete orphaned (a removed
	// attachment's, or a deleted ticket's attachments'). The caller deletes
	// them once the command has committed; never sent.
	Objects []string `json:"-"`
}

// --- id resolution --------------------------------------------------------

// refs maps batch temp refs ($name) to ticket numbers; nil outside batches.
type refs map[string]uint32

func (tx *Tx) resolve(r refs, s string) (uint32, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "$") {
		n, ok := r[s]
		if !ok {
			return 0, model.Invalid("unknown ref %q", s).WithHint("refs must be defined by an earlier create in the same batch")
		}
		return n, nil
	}
	return tx.s.Resolve(s)
}

// Resolve maps an external ticket id to its internal number (State.Resolve).
func (tx *Tx) Resolve(id string) (uint32, error) { return tx.s.Resolve(id) }

func (tx *Tx) mustTicket(n uint32) (*model.Ticket, error) {
	t := tx.s.ticket(n)
	if t == nil {
		return nil, model.NotFound("ticket not found")
	}
	return t, nil
}

// --- validation helpers ---------------------------------------------------

func validTitle(s string) error {
	if strings.TrimSpace(s) == "" {
		return model.Invalid("title is required")
	}
	if utf8.RuneCountInString(s) > MaxTitle {
		return model.Invalid("title longer than %d characters", MaxTitle)
	}
	return nil
}

// validBody guards new writes only; replay never checks it, so older, larger
// bodies still load. The web UI checks the same limit (web/src/lib/limits.ts).
func validBody(s string) error {
	if len(s) > MaxBody {
		return model.Invalid("body larger than %d bytes (512 KiB)", MaxBody).WithHint("link to large logs or files instead")
	}
	return nil
}

func validLabelName(l string) error {
	if l == "" || len(l) > MaxLabel {
		return model.Invalid("label %q must be 1-%d characters", l, MaxLabel)
	}
	for _, r := range l {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune(":_-./", r)) {
			return model.Invalid("label %q has invalid character %q", l, r).WithHint("labels use a-z 0-9 : _ - . / (e.g. area:auth)")
		}
	}
	if strings.Count(l, ":") > 1 || strings.HasPrefix(l, ":") || strings.HasSuffix(l, ":") {
		return model.Invalid("label %q: use key:value with a single colon", l)
	}
	return nil
}

func (tx *Tx) labelIDs(names []string) ([]uint32, error) {
	if len(names) > MaxLabels {
		return nil, model.Invalid("at most %d labels", MaxLabels)
	}
	out := make([]uint32, 0, len(names))
	for _, raw := range names {
		l := NormalizeLabel(raw)
		if err := validLabelName(l); err != nil {
			return nil, err
		}
		if id, ok := tx.s.labelByName[l]; ok {
			out = append(out, id)
			continue
		}
		if tx.s.settings.StrictLabels {
			e := model.Errf(model.CodeUnknownLabel, "unknown label %q (strict labels are on)", l)
			if sug := tx.s.suggestLabel(l); sug != "" {
				e = e.WithHint(fmt.Sprintf("did you mean %q?", sug)).With("suggestion", sug)
			} else {
				e = e.WithHint("an admin must create new labels")
			}
			return nil, e
		}
		out = append(out, tx.intern(l))
	}
	return sortedUnique(out), nil
}

func validMeta(m json.RawMessage) (json.RawMessage, error) {
	if len(m) == 0 {
		return nil, nil
	}
	if len(m) > MaxMeta {
		return nil, model.Invalid("meta larger than %d bytes", MaxMeta)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(m, &obj); err != nil {
		return nil, model.Invalid("meta must be a JSON object")
	}
	if obj == nil {
		return nil, nil
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, m); err != nil {
		return nil, model.Invalid("meta: %v", err)
	}
	return buf.Bytes(), nil
}

func validPriority(p *int, def uint8) (uint8, error) {
	if p == nil {
		return def, nil
	}
	if *p < model.MinPriority || *p > model.MaxPriority {
		return 0, model.Invalid("priority must be %d-%d (0 = most urgent)", model.MinPriority, model.MaxPriority)
	}
	return uint8(*p), nil
}

// linkList validates and resolves links: each is a ticket (id) or an http(s)
// URL, never both. Duplicates collapse to the first.
func (tx *Tx) linkList(r refs, in []LinkView) ([]model.Link, error) {
	out := make([]model.Link, 0, len(in))
	for _, l := range in {
		ml, err := tx.link(r, l)
		if err != nil {
			return nil, err
		}
		if slices.Contains(out, ml) {
			continue
		}
		// Checked per link, so the dedupe scan stays bounded however many
		// links one request sends.
		if len(out) == MaxLinks {
			return nil, model.Invalid("at most %d links", MaxLinks)
		}
		out = append(out, ml)
	}
	return out, nil
}

func (tx *Tx) link(r refs, l LinkView) (model.Link, error) {
	typ := strings.ToLower(strings.TrimSpace(l.Type))
	if typ == "" || len(typ) > 32 {
		return model.Link{}, model.Invalid("link type is required (e.g. relates, duplicates, mr)")
	}
	id, raw := strings.TrimSpace(l.Target), strings.TrimSpace(l.URL)
	switch {
	case id != "" && raw != "":
		return model.Link{}, model.Invalid("a link has id or url, not both").WithHint(`{"type":"relates","id":"T-12"} or {"type":"mr","url":"https://..."}`)
	case raw != "":
		if err := validURL(raw); err != nil {
			return model.Link{}, err
		}
		return model.Link{Type: typ, URL: raw}, nil
	case id == "":
		return model.Link{}, model.Invalid("a link needs id (a ticket) or url").WithHint(`{"type":"relates","id":"T-12"} or {"type":"mr","url":"https://..."}`)
	}
	n, err := tx.resolve(r, id)
	if err != nil {
		return model.Link{}, err
	}
	return model.Link{Type: typ, Target: n}, nil
}

func validURL(raw string) error {
	if len(raw) > MaxURL {
		return model.Invalid("link url longer than %d bytes", MaxURL)
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return model.Invalid("link url must be an absolute http(s) URL").WithHint("e.g. https://gitlab.example.com/group/repo/-/merge_requests/12")
	}
	return nil
}

// depList resolves and validates dependencies for ticket n (no self, no cycles).
func (tx *Tx) depList(r refs, n uint32, in []string) ([]uint32, error) {
	if len(in) > MaxDeps {
		return nil, model.Invalid("at most %d dependencies", MaxDeps)
	}
	out := make([]uint32, 0, len(in))
	for _, s := range in {
		d, err := tx.resolve(r, s)
		if err != nil {
			return nil, err
		}
		if d == n {
			return nil, model.Invalid("%s cannot depend on itself", tx.s.id(n))
		}
		out = append(out, d)
	}
	return sortedUnique(out), nil
}

// checkNewDeps rejects any dependency edge n→d that would close a cycle.
func (tx *Tx) checkNewDeps(n uint32, old, deps []uint32) error {
	for _, d := range deps {
		if slices.Contains(old, d) {
			continue
		}
		if path := tx.s.pathTo(d, n); path != nil {
			cyc := append([]uint32{n}, path...)
			return model.Errf(model.CodeCycle, "dependency would create a cycle: %s", strings.Join(tx.s.ids(cyc), " → ")).
				With("cycle", tx.s.ids(cyc))
		}
	}
	return nil
}

func (tx *Tx) checkParent(n, p uint32) error {
	if p == 0 {
		return nil
	}
	if p == n {
		return model.Invalid("%s cannot be its own parent", tx.s.id(n))
	}
	for cur, hops := p, 0; cur != 0; hops++ {
		if cur == n {
			return model.Errf(model.CodeCycle, "parent chain would loop through %s", tx.s.id(n))
		}
		t := tx.s.ticket(cur)
		if t == nil || hops > 10000 {
			break
		}
		cur = t.Parent
	}
	return nil
}

// --- create ---------------------------------------------------------------

func (tx *Tx) create(r refs, in *CreateInput) (*model.Ticket, error) {
	s := tx.s
	if err := validTitle(in.Title); err != nil {
		return nil, err
	}
	if err := validBody(in.Body); err != nil {
		return nil, err
	}
	proj, err := s.createProject(in.Project)
	if err != nil {
		return nil, err
	}
	num, err := tx.createNum(proj, in.Num)
	if err != nil {
		return nil, err
	}
	reporter, created, err := tx.attribution(in.Reporter, in.CreatedAt)
	if err != nil {
		return nil, err
	}
	n := s.nextN()
	t := &model.Ticket{
		N: n, Project: proj.ID, Num: num, Title: in.Title, Body: in.Body,
		Reporter: reporter, Version: 1,
		CreatedAt: created, UpdatedAt: tx.now,
	}
	if t.Assignee, err = tx.assignee(in.Assignee, ""); err != nil {
		return nil, err
	}
	if in.Status != "" {
		st, err := s.lookupStatus(in.Status)
		if err != nil {
			return nil, err
		}
		t.StatusID = st.ID
	} else {
		t.StatusID = s.settings.ReadyStatusID
	}
	if t.Priority, err = validPriority(in.Priority, model.DefaultPriority); err != nil {
		return nil, err
	}
	if t.Labels, err = tx.labelIDs(in.Labels); err != nil {
		return nil, err
	}
	if in.Parent != "" {
		if t.Parent, err = tx.resolve(r, in.Parent); err != nil {
			return nil, err
		}
	}
	// A new ticket has no dependents, so its edges cannot form a cycle.
	if t.DependsOn, err = tx.depList(r, n, in.DependsOn); err != nil {
		return nil, err
	}
	if t.Links, err = tx.linkList(r, in.Links); err != nil {
		return nil, err
	}
	if t.Meta, err = validMeta(in.Meta); err != nil {
		return nil, err
	}
	if in.Ref != "" {
		if !strings.HasPrefix(in.Ref, "$") {
			return nil, model.Invalid("ref %q must start with $", in.Ref)
		}
		if r == nil {
			return nil, model.Invalid("ref is only valid inside a batch")
		}
		if _, dup := r[in.Ref]; dup {
			return nil, model.Invalid("ref %q defined twice", in.Ref)
		}
		r[in.Ref] = n
	}
	t.CreatedSeq = tx.seq() + 1
	t.UpdatedSeq = t.CreatedSeq
	tx.put(nil, t)
	prevNext := s.nextTicket
	s.nextTicket = n + 1
	tx.undo = append(tx.undo, func() { s.nextTicket = prevNext })
	np := *proj
	np.NextNum = t.Num + 1
	tx.setProject(proj.ID, &np)
	fm := s.fieldMap(t)
	tx.withAttribution(fm, "reporter", t.Reporter, t.CreatedAt)
	tx.emit(model.EvTicketCreated, n, fm)
	return t, nil
}

// attribution is who wrote something and when: the actor and now, or, for
// an import (admin only), the original author and time. A historical name
// need not be a member: people leave, and a local board's names are agents.
// The event's actor stays the importer, so the log still says who did it.
func (tx *Tx) attribution(who string, at *time.Time) (string, time.Time, error) {
	if who == "" && at == nil {
		return tx.actor.Name, tx.now, nil
	}
	if !tx.actor.Can(model.ScopeAdmin) {
		return "", time.Time{}, model.Forbidden("reporter, author and created_at need admin scope").
			WithHint("they keep an import's original attribution; leave them out to write as yourself")
	}
	if err := CheckAttribution(who, at, tx.now); err != nil {
		return "", time.Time{}, err
	}
	name, when := tx.actor.Name, tx.now
	if who != "" {
		name = strings.TrimSpace(who)
	}
	if at != nil {
		when = at.UTC()
	}
	return name, when, nil
}

// CheckAttribution is what create and comment refuse in an import's
// historical author (who, "" for none) or time (at, nil for none), so an
// importer can check a whole source before it writes.
func CheckAttribution(who string, at *time.Time, now time.Time) error {
	if who != "" {
		name := strings.TrimSpace(who)
		if name == "" || name == "me" || name == "-" || utf8.RuneCountInString(name) > MaxPrincipal ||
			strings.ContainsFunc(name, unicode.IsControl) {
			return model.Invalid("author %q: 1-%d characters, no control characters, not me or -", who, MaxPrincipal)
		}
	}
	if at != nil {
		if at.After(now) {
			return model.Invalid("created_at %s is in the future", at.Format(time.RFC3339))
		}
		// The store keeps times as Unix nanoseconds, which can't hold a
		// date before 1678; nothing a tracker holds predates 1970.
		if at.Before(time.Unix(0, 0)) {
			return model.Invalid("created_at %s is before 1970", at.Format(time.RFC3339))
		}
	}
	return nil
}

// withAttribution adds the historical author (under key) and time to an
// event payload, each only when it differs from the event's actor and
// time; replay falls back to those, so ordinary events are unchanged.
func (tx *Tx) withAttribution(p map[string]any, key, who string, at time.Time) {
	if who != tx.actor.Name {
		p[key] = who
	}
	if !at.Equal(tx.now) {
		p["created_at"] = at
	}
}

// createNum is a new ticket's number: the project's next, or an explicit
// one (admin only, for imports that keep their source's numbers). An
// explicit number is at least the next, and the next moves past it, so a
// number is never issued twice or reused after a delete.
func (tx *Tx) createNum(proj *model.Project, num *uint32) (uint32, error) {
	if num == nil {
		return proj.NextNum, nil
	}
	if !tx.actor.Can(model.ScopeAdmin) {
		return 0, model.Forbidden("num needs admin scope").WithHint("leave num out to take the project's next number")
	}
	if *num < proj.NextNum {
		return 0, model.Invalid("num %d is below %s's next number, %d: numbers are never reused", *num, proj.Prefix, proj.NextNum).
			With("next_num", proj.NextNum)
	}
	if *num > MaxNum {
		return 0, model.Invalid("num larger than %d", MaxNum)
	}
	return *num, nil
}

// createProject picks a new ticket's project: the one named, else the
// workspace's only project. With several, the caller must say which: a
// default would put tickets on the wrong project silently.
func (s *State) createProject(prefix string) (*model.Project, error) {
	if strings.TrimSpace(prefix) != "" {
		return s.lookupProject(prefix)
	}
	if p, ok := s.onlyProject(); ok {
		return p, nil
	}
	if len(s.projectList()) == 0 {
		return nil, model.Invalid("the workspace has no projects yet; a ticket needs one").WithHint(NoProjectsHint)
	}
	return nil, model.Invalid("project is required: this workspace has several").WithHint(s.projectsHint())
}

// Create is a single-ticket create.
func (tx *Tx) Create(in *CreateInput) (*WriteResult, error) {
	t, err := tx.create(nil, in)
	if err != nil {
		return nil, err
	}
	return &WriteResult{ID: tx.s.id(t.N), Version: t.Version}, nil
}

// --- update ---------------------------------------------------------------

func (tx *Tx) update(r refs, n uint32, in *UpdateInput) (*WriteResult, error) {
	s := tx.s
	old, err := tx.mustTicket(n)
	if err != nil {
		return nil, err
	}
	if in.IfVersion != nil && *in.IfVersion != old.Version {
		cur := s.view(old, DefaultFields)
		return nil, model.Conflict("%s is at version %d, not %d", tx.s.id(n), old.Version, *in.IfVersion).
			With("current_version", old.Version).With("current", cur).
			WithHint("re-apply your change against the current version")
	}
	t := old.Clone()
	if in.Title != nil {
		if err := validTitle(*in.Title); err != nil {
			return nil, err
		}
		t.Title = *in.Title
	}
	if in.Body != nil {
		if err := validBody(*in.Body); err != nil {
			return nil, err
		}
		t.Body = *in.Body
	}
	if in.Status != nil {
		st, err := s.lookupStatus(*in.Status)
		if err != nil {
			return nil, err
		}
		t.StatusID = st.ID
	}
	if in.Assignee != nil {
		if t.Assignee, err = tx.assignee(*in.Assignee, old.Assignee); err != nil {
			return nil, err
		}
	}
	if t.Priority, err = validPriority(in.Priority, t.Priority); err != nil {
		return nil, err
	}
	if in.Labels != nil || len(in.AddLabels) > 0 || len(in.RemoveLabels) > 0 {
		names := s.labelSet(t.Labels)
		if in.Labels != nil {
			names = *in.Labels
		}
		names = append(slices.Clone(names), in.AddLabels...)
		rm := map[string]bool{}
		for _, l := range in.RemoveLabels {
			rm[NormalizeLabel(l)] = true
		}
		keep := names[:0]
		for _, l := range names {
			if !rm[NormalizeLabel(l)] {
				keep = append(keep, l)
			}
		}
		if t.Labels, err = tx.labelIDs(keep); err != nil {
			return nil, err
		}
	}
	if in.Parent != nil {
		t.Parent = 0
		if *in.Parent != "" {
			if t.Parent, err = tx.resolve(r, *in.Parent); err != nil {
				return nil, err
			}
		}
		if err := tx.checkParent(n, t.Parent); err != nil {
			return nil, err
		}
	}
	if in.DependsOn != nil || len(in.AddDeps) > 0 || len(in.RemoveDeps) > 0 {
		cur := tx.s.ids(t.DependsOn)
		if in.DependsOn != nil {
			cur = *in.DependsOn
		}
		cur = append(slices.Clone(cur), in.AddDeps...)
		deps, err := tx.depList(r, n, cur)
		if err != nil {
			return nil, err
		}
		rmDeps, err := tx.depList(r, 0, in.RemoveDeps)
		if err != nil {
			return nil, err
		}
		deps = slices.DeleteFunc(deps, func(d uint32) bool { return slices.Contains(rmDeps, d) })
		if err := tx.checkNewDeps(n, old.DependsOn, deps); err != nil {
			return nil, err
		}
		t.DependsOn = deps
	}
	if in.Links != nil || len(in.AddLinks) > 0 || len(in.RemoveLinks) > 0 {
		cur := tx.s.linkViews(t.Links)
		if in.Links != nil {
			cur = *in.Links
		}
		links, err := tx.linkList(r, append(slices.Clone(cur), in.AddLinks...))
		if err != nil {
			return nil, err
		}
		rm := make([]model.Link, 0, len(in.RemoveLinks))
		for _, l := range in.RemoveLinks {
			ml, err := tx.link(r, l)
			if err != nil {
				return nil, err
			}
			rm = append(rm, ml)
		}
		t.Links = slices.DeleteFunc(links, func(l model.Link) bool { return slices.Contains(rm, l) })
	}
	if len(in.Meta) > 0 {
		if string(in.Meta) == "null" {
			t.Meta = nil
		} else if t.Meta, err = validMeta(in.Meta); err != nil {
			return nil, err
		}
	}
	return tx.commitTicket(old, t)
}

// commitTicket publishes t as the new version of old (if anything changed),
// handling the status-transition side effects: lease release + unblocking.
func (tx *Tx) commitTicket(old, t *model.Ticket) (*WriteResult, error) {
	s := tx.s
	n := t.N
	diff := s.diffMap(old, t)
	if len(diff) == 1 { // only "version": no-op
		return &WriteResult{ID: tx.s.id(n), Version: old.Version}, nil
	}
	t.Version = old.Version + 1
	diff["version"] = t.Version
	t.UpdatedAt = tx.now
	t.UpdatedSeq = tx.seq() + 1
	wasSat := s.statuses[old.StatusID].Satisfies()
	tx.put(old, t)
	tx.emit(model.EvTicketUpdated, n, diff)

	// The event above is already marshalled; from here diff is the response.
	// Title, body and meta are stored as sent (meta only compacted), so they
	// are named, not echoed: the client already has the value (design §12).
	res := &WriteResult{ID: tx.s.id(n), Version: t.Version, Changed: diff}
	delete(diff, "status_id")
	delete(diff, "version")
	for _, k := range [...]string{"title", "body", "meta"} {
		if _, ok := diff[k]; ok {
			diff[k] = true
		}
	}
	if old.StatusID != t.StatusID {
		if l := s.leases[n]; l != nil {
			tx.setLease(n, nil)
			tx.emit(model.EvLeaseReleased, n, map[string]any{"holder": l.Holder, "reason": "status_changed"})
		}
		if !wasSat && s.statuses[t.StatusID].Satisfies() {
			for _, x := range s.unblocks[n] {
				if s.openDeps[x] == 0 && !s.satisfied(x) {
					res.Unblocked = append(res.Unblocked, tx.s.id(x))
				}
			}
		}
	}
	return res, nil
}

// Update applies a CAS-guarded patch.
func (tx *Tx) Update(n uint32, in *UpdateInput) (*WriteResult, error) {
	return tx.update(nil, n, in)
}

// --- transitions ----------------------------------------------------------

func (tx *Tx) moveTo(n uint32, st model.Status, ifVersion *uint64) (*WriteResult, error) {
	old, err := tx.mustTicket(n)
	if err != nil {
		return nil, err
	}
	if ifVersion != nil && *ifVersion != old.Version {
		return nil, model.Conflict("%s is at version %d, not %d", tx.s.id(n), old.Version, *ifVersion).
			With("current_version", old.Version)
	}
	t := old.Clone()
	t.StatusID = st.ID
	return tx.commitTicket(old, t)
}

// Complete moves n to the first done-category status.
func (tx *Tx) Complete(n uint32, ifVersion *uint64) (*WriteResult, error) {
	st, ok := tx.s.firstInCategory(model.Done)
	if !ok {
		return nil, model.Invalid("workspace has no done status")
	}
	return tx.moveTo(n, st, ifVersion)
}

// Advance moves n to status to, or, when to is empty, to the next status in
// (category, position) order, skipping cancelled-category statuses.
// Transitions are open: to may be any status, backwards included; moving to
// the current status is a no-op.
//
// A move releases the lease, unless hold is set: then the caller, who must
// hold the lease, keeps it in the new status with the same length, in the
// same transaction, so the ticket is never claimable in between (T-77).
func (tx *Tx) Advance(n uint32, to string, ifVersion *uint64, hold bool) (*WriteResult, error) {
	s := tx.s
	t, err := tx.mustTicket(n)
	if err != nil {
		return nil, err
	}
	var st model.Status
	found := to != ""
	if found {
		if st, err = s.lookupStatus(to); err != nil {
			return nil, err
		}
	} else {
		i := slices.Index(s.order, t.StatusID)
		for j := i + 1; j < len(s.order); j++ {
			if c := s.statuses[s.order[j]]; c.Category != model.Cancelled {
				st, found = c, true
				break
			}
		}
		if !found {
			return nil, model.Invalid("%s is already in its final status (%s)", tx.s.id(n), s.statusName(t.StatusID)).
				WithHint("name a target status with to")
		}
	}
	if !hold {
		return tx.moveTo(n, st, ifVersion)
	}
	l, err := tx.heldBy(n)
	if err != nil {
		return nil, err
	}
	if c := st.Category; c == model.Done || c == model.Cancelled {
		return nil, model.Invalid("%s can't be held in %s: it's finished", tx.s.id(n), st.Name).
			WithHint("advance without hold, or use complete")
	}
	ttl := leaseLength(l)
	res, err := tx.moveTo(n, st, ifVersion)
	if err != nil {
		return nil, err
	}
	if s.leases[n] == nil { // moved: the status change released it
		tx.lease(n, st.ID, ttl, l.Agent) // a hold keeps the lease, its agent too
	}
	nl := s.leases[n]
	res.Lease = &LeaseView{Holder: nl.Holder, Agent: nl.Agent, Status: s.statusName(nl.StatusID), ExpiresAt: nl.ExpiresAt}
	return res, nil
}

// heldBy returns n's lease if the caller holds it. Unlike leaseFor there is
// no admin override: holding keeps your own lease, never takes another's.
func (tx *Tx) heldBy(n uint32) (*model.Lease, error) {
	id := tx.s.id(n)
	l := tx.s.leases[n]
	if l == nil {
		return nil, model.Invalid("%s has no active lease", id).WithHint("you don't hold " + id + "; claim it instead")
	}
	if l.Holder != tx.actor.Name {
		return nil, leaseHeld(id, l).WithHint("you don't hold " + id + "; claim it instead")
	}
	return l, nil
}

// --- leases ---------------------------------------------------------------

func leaseTTL(d time.Duration) (time.Duration, error) {
	if d == 0 {
		return DefaultLeaseTTL, nil
	}
	if d < MinLeaseTTL || d > MaxLeaseTTL {
		return 0, model.Invalid("lease ttl must be between %s and %s", MinLeaseTTL, MaxLeaseTTL)
	}
	return d, nil
}

// Claim atomically leases the most urgent, oldest claimable ticket.
func (tx *Tx) Claim(in *ClaimInput) (*ClaimResult, error) {
	s := tx.s
	ttl, err := leaseTTL(in.TTL)
	if err != nil {
		return nil, err
	}
	statusID := s.settings.ReadyStatusID
	if in.Status != "" {
		st, err := s.lookupStatus(in.Status)
		if err != nil {
			return nil, err
		}
		statusID = st.ID
	}
	q := &Query{Project: in.Project, Statuses: []string{s.statusName(statusID)}, Labels: in.Labels, Parent: in.Parent}
	q.Assignee = ResolveMe(in.Assignee, tx.actor.Name)
	cand, err := s.compile(q)
	if err != nil {
		return nil, err
	}
	cand.AndNot(s.leased)
	cand.AndNot(s.depsOpen)
	cand.AndNot(s.kidsOpen) // containers: the work is in their children
	for p := range s.byPrio {
		if !cand.Intersects(s.byPrio[p]) {
			continue
		}
		c := cand.Clone()
		c.And(s.byPrio[p])
		n := c.Minimum()
		v := tx.lease(n, statusID, ttl, tx.actor.Agent)
		return &ClaimResult{Ticket: &v}, nil
	}
	return &ClaimResult{}, nil
}

// ClaimIDs leases every named ticket, in whatever status it is in, or none:
// if any can't be claimed, the result says why for each that can't and
// nothing is leased.
func (tx *Tx) ClaimIDs(in *ClaimIDsInput) (*ClaimIDsResult, error) {
	s := tx.s
	ttl, err := leaseTTL(in.TTL)
	if err != nil {
		return nil, err
	}
	if len(in.IDs) == 0 {
		return nil, model.Invalid("ids is required").WithHint("to take the next ticket from a queue, use claim_next")
	}
	if len(in.IDs) > MaxClaimIDs {
		return nil, model.Invalid("at most %d ids per claim", MaxClaimIDs)
	}
	var picked []uint32
	var why map[string]string
	for _, raw := range in.IDs {
		n, err := s.Resolve(raw)
		if err != nil {
			if !isNotFound(err) {
				return nil, err
			}
			id, cerr := s.CanonicalID(raw)
			if cerr != nil {
				id = strings.TrimSpace(raw)
			}
			if why == nil {
				why = map[string]string{}
			}
			why[id] = "not found"
			continue
		}
		if !slices.Contains(picked, n) {
			picked = append(picked, n)
		}
	}
	for _, n := range picked {
		if r := s.whyNotClaimable(n); r != "" {
			if why == nil {
				why = map[string]string{}
			}
			why[s.id(n)] = r
		}
	}
	if why != nil {
		return &ClaimIDsResult{Why: why}, nil
	}
	res := &ClaimIDsResult{Tickets: make([]View, 0, len(picked))}
	for _, n := range picked {
		res.Tickets = append(res.Tickets, tx.lease(n, s.tickets[n].StatusID, ttl, tx.actor.Agent))
	}
	return res, nil
}

// lease gives ticket n to the caller, as agent (see model.Lease), for ttl,
// claimed from status statusID, and returns the claim view of it.
func (tx *Tx) lease(n uint32, statusID uint16, ttl time.Duration, agent string) View {
	s := tx.s
	tx.seeAgent(tx.actor.Name, agent) // a new identity's avatar comes first (T-191)
	l := &model.Lease{Holder: tx.actor.Name, Agent: agent, StatusID: statusID, AcquiredAt: tx.now, RenewedAt: tx.now, ExpiresAt: tx.now.Add(ttl)}
	tx.setLease(n, l)
	p := map[string]any{
		"holder": l.Holder, "status": s.statusName(statusID), "status_id": statusID,
		"expires_at": l.ExpiresAt,
	}
	if agent != "" {
		p["agent"] = agent
	}
	tx.emit(model.EvLeaseAcquired, n, p)
	return s.view(s.tickets[n], DefaultFields|FBody|FLease|FParent|FDependsOn)
}

// leasedBy names a lease's holder, with its agent when it has one:
// "brendan (fizz)".
func leasedBy(l *model.Lease) string {
	if l.Agent == "" {
		return l.Holder
	}
	return l.Holder + " (" + l.Agent + ")"
}

// leaseHeld is the lease_held error for ticket id, leased by l.
func leaseHeld(id string, l *model.Lease) *model.Error {
	e := model.Errf(model.CodeLeaseHeld, "%s is leased by %s", id, leasedBy(l)).
		With("holder", l.Holder).With("expires_at", l.ExpiresAt)
	if l.Agent != "" {
		e.With("agent", l.Agent)
	}
	return e
}

// whyNotClaimable explains, in a few words, why ticket n can't be claimed by
// hand, or returns "" when it can.
func (s *State) whyNotClaimable(n uint32) string {
	t := s.ticket(n)
	if t == nil {
		return "not found"
	}
	if c := s.statuses[t.StatusID].Category; c == model.Done || c == model.Cancelled {
		return fmt.Sprintf("status %s (finished)", s.statusName(t.StatusID))
	}
	switch {
	case s.leases[n] != nil:
		l := s.leases[n]
		return fmt.Sprintf("leased by %s until %s", leasedBy(l), l.ExpiresAt.UTC().Format(time.RFC3339))
	case s.depsOpen.Contains(n):
		return "blocked by " + strings.Join(s.ids(s.openDepIDs(n)), ", ")
	case s.kidsOpen.Contains(n):
		return "has open children"
	}
	return ""
}

func (tx *Tx) leaseFor(n uint32) (*model.Lease, error) {
	if _, err := tx.mustTicket(n); err != nil {
		return nil, err
	}
	l := tx.s.leases[n]
	if l == nil {
		return nil, model.Errf(model.CodeInvalid, "%s has no active lease", tx.s.id(n)).WithHint("claim it first")
	}
	if l.Holder != tx.actor.Name && !tx.actor.Can(model.ScopeAdmin) {
		return nil, leaseHeld(tx.s.id(n), l)
	}
	return l, nil
}

// leaseLength is a lease's own length: the TTL it was claimed with. The claim
// set ExpiresAt = RenewedAt + ttl from one instant and every heartbeat keeps
// that difference, so it needs no field of its own and survives replay and a
// reload from the leases table. Clamped only in case a row predates renewed_at.
func leaseLength(l *model.Lease) time.Duration {
	return min(max(l.ExpiresAt.Sub(l.RenewedAt), MinLeaseTTL), MaxLeaseTTL)
}

// Heartbeat renews the caller's lease by its own length from now. It takes no
// TTL: only the claim sets a lease's length.
func (tx *Tx) Heartbeat(n uint32) (*LeaseResult, error) {
	l, err := tx.leaseFor(n)
	if err != nil {
		return nil, err
	}
	ttl := leaseLength(l)
	nl := *l
	nl.RenewedAt = tx.now
	nl.ExpiresAt = tx.now.Add(ttl)
	tx.setLease(n, &nl)
	tx.emit(model.EvLeaseRenewed, n, map[string]any{"holder": nl.Holder, "expires_at": nl.ExpiresAt})
	return &LeaseResult{ID: tx.s.id(n), Holder: nl.Holder, ExpiresAt: nl.ExpiresAt}, nil
}

// Release gives up a lease without changing status.
func (tx *Tx) Release(n uint32) (*WriteResult, error) {
	l, err := tx.leaseFor(n)
	if err != nil {
		return nil, err
	}
	tx.setLease(n, nil)
	tx.emit(model.EvLeaseReleased, n, map[string]any{"holder": l.Holder, "reason": "released"})
	return &WriteResult{ID: tx.s.id(n), Version: tx.s.tickets[n].Version}, nil
}

// ExpireLeases removes every lease that expired at or before now.
func (tx *Tx) ExpireLeases() int {
	s := tx.s
	count := 0
	for {
		exp, ok := s.nextExpiry()
		if !ok || exp > tx.now.UnixNano() {
			return count
		}
		e := s.leaseExp[0]
		l := s.leases[e.n]
		tx.setLease(e.n, nil)
		tx.emit(model.EvLeaseExpired, e.n, map[string]any{"holder": l.Holder})
		count++
	}
}

// --- comments -------------------------------------------------------------

// Comment adds a comment; outcome is "" (an ordinary comment) or a stage's
// result, model.OutcomePassed or model.OutcomeFailed.
func (tx *Tx) Comment(n uint32, body, outcome string) (*CommentResult, error) {
	return tx.CommentAs(n, body, outcome, "", nil)
}

// CommentAs is Comment with an import's original author and time (admin
// only; "" and nil are the actor and now). Such a comment can't carry a
// live outcome: an old stage result stays in the text.
func (tx *Tx) CommentAs(n uint32, body, outcome, who string, at *time.Time) (*CommentResult, error) {
	s := tx.s
	if _, err := tx.mustTicket(n); err != nil {
		return nil, err
	}
	if strings.TrimSpace(body) == "" {
		return nil, model.Invalid("comment body is required")
	}
	if len(body) > MaxComment {
		return nil, model.Invalid("comment larger than %d bytes", MaxComment)
	}
	if outcome != "" && outcome != model.OutcomePassed && outcome != model.OutcomeFailed {
		return nil, model.Invalid("outcome is passed or failed, not %q", outcome)
	}
	if outcome != "" && (who != "" || at != nil) {
		return nil, model.Invalid("an imported comment (author or created_at) can't carry an outcome").
			WithHint("put the original outcome in the comment's text")
	}
	author, created, err := tx.attribution(who, at)
	if err != nil {
		return nil, err
	}
	id := s.nextComment
	s.nextComment++
	tx.undo = append(tx.undo, func() { s.nextComment-- })
	tx.setCommentOwner(id, n, author)
	p := map[string]any{"comment": id, "body": body}
	tx.withAttribution(p, "author", author, created)
	if outcome != "" {
		p["outcome"] = outcome
		k := len(s.outcomes)
		s.addOutcome(id, tx.actor.Agent, outcome, tx.now)
		tx.undo = append(tx.undo, func() { s.outcomes = s.outcomes[:k] })
	}
	// The agent is the name of the token the request authenticated with,
	// as on lease.*; never a request field (T-203).
	if tx.actor.Agent != "" {
		p["agent"] = tx.actor.Agent
	}
	tx.emit(model.EvCommentAdded, n, p)
	tx.comments = append(tx.comments, model.Comment{
		ID: id, N: n, Author: author, Agent: tx.actor.Agent, Body: body, Outcome: outcome, Seq: tx.seq(), CreatedAt: created,
	})
	return &CommentResult{ID: tx.s.id(n), Comment: id}, nil
}

// --- attachments ----------------------------------------------------------

// AttachInput is an uploaded file's metadata; the bytes are already in the
// blob store as Object.
type AttachInput struct {
	Name        string
	ContentType string
	Size        int64
	SHA256      string
	Object      string
}

// CheckAttachmentName validates a file name: 1-255 bytes of UTF-8 with no
// path separators or control characters.
func CheckAttachmentName(name string) error {
	if name == "" {
		return model.Invalid("file name is required").WithHint("pass name=<file name>")
	}
	if len(name) > MaxAttachmentName {
		return model.Invalid("file name longer than %d bytes", MaxAttachmentName)
	}
	if !utf8.ValidString(name) || name == "." || name == ".." {
		return model.Invalid("file name %q is not valid", name)
	}
	for _, r := range name {
		if r == '/' || r == '\\' || r < 0x20 || r == 0x7f {
			return model.Invalid("file name %q has a path separator or control character", name)
		}
	}
	return nil
}

// Attach records an uploaded file on ticket n. It does not bump the
// ticket's version.
func (tx *Tx) Attach(n uint32, in AttachInput) (*AttachResult, error) {
	s := tx.s
	if _, err := tx.mustTicket(n); err != nil {
		return nil, err
	}
	if err := CheckAttachmentName(in.Name); err != nil {
		return nil, err
	}
	if in.ContentType == "" || len(in.ContentType) > 255 || in.Size < 0 || len(in.SHA256) != 64 || in.Object == "" || len(in.Object) > 64 {
		return nil, model.Invalid("attachment metadata is incomplete")
	}
	cur := s.attach[n]
	if len(cur) >= MaxAttachments {
		return nil, model.Invalid("%s already has %d attachments", tx.s.id(n), MaxAttachments).
			WithHint("remove some first")
	}
	id := s.nextAttach
	s.nextAttach++
	tx.undo = append(tx.undo, func() { s.nextAttach-- })
	a := model.Attachment{ID: id, Name: in.Name, Size: in.Size, ContentType: in.ContentType,
		SHA256: in.SHA256, Object: in.Object, Author: tx.actor.Name, CreatedAt: tx.now}
	tx.setAttachments(n, append(slices.Clip(cur), a))
	tx.emit(model.EvAttachmentAdded, n, map[string]any{
		"attachment": id, "name": a.Name, "size": a.Size, "content_type": a.ContentType, "sha256": a.SHA256,
		"object": a.Object,
	})
	tx.atts = append(tx.atts, AttachmentRow{N: n, Attachment: a})
	return &AttachResult{ID: tx.s.id(n), Attachment: id}, nil
}

// Detach removes attachment id from ticket n. Any write token may. Its
// stored object is returned in Objects for the caller to delete after the
// commit; the writer does no blob IO.
func (tx *Tx) Detach(n uint32, id uint64) (*DeleteResult, error) {
	s := tx.s
	if !tx.actor.Can(model.ScopeWrite) {
		return nil, model.Forbidden("removing an attachment needs write scope")
	}
	if _, err := tx.mustTicket(n); err != nil {
		return nil, err
	}
	cur := s.attach[n]
	i := slices.IndexFunc(cur, func(a model.Attachment) bool { return a.ID == id })
	if i < 0 {
		return nil, model.NotFound("attachment %d not found on %s", id, tx.s.id(n))
	}
	tx.setAttachments(n, slices.Concat(cur[:i], cur[i+1:]))
	tx.delAtts = append(tx.delAtts, id)
	tx.emit(model.EvAttachmentRemoved, n, map[string]any{"attachment": id})
	return &DeleteResult{ID: tx.s.id(n), Attachment: id, Deleted: true, Objects: objects(cur[i : i+1])}, nil
}

// --- deletes (admin) -------------------------------------------------------

// CancelInsteadHint steers a caller away from deleting: cancelling keeps the
// ticket and its history.
const CancelInsteadHint = "cancel it instead (status: cancelled) to keep its history"

// OwnCommentHint explains who may delete a comment.
const OwnCommentHint = "only the comment's author or an admin can delete it"

// Delete permanently removes ticket n. It requires admin scope and the
// version the caller read, and refuses while another principal holds the
// lease, while the ticket has children, or while an open ticket depends on
// it. Edges into n from the remaining tickets (satisfied dependents, links)
// are stripped first as ordinary updates, so the log states every change.
// The ticket's earlier events stay in the log; its id is never reused. Its
// attachments' stored objects are returned in Objects for the caller to
// delete after the commit.
func (tx *Tx) Delete(n uint32, ifVersion *uint64) (*DeleteResult, error) {
	s := tx.s
	if !tx.actor.Can(model.ScopeAdmin) {
		return nil, model.Forbidden("deleting a ticket needs admin scope").WithHint(CancelInsteadHint)
	}
	old, err := tx.mustTicket(n)
	if err != nil {
		return nil, err
	}
	id := tx.s.id(n)
	if ifVersion == nil {
		return nil, model.Invalid("if_version is required to delete %s", id).
			WithHint("pass the version you read, so a ticket that changed since is not deleted")
	}
	if *ifVersion != old.Version {
		return nil, model.Conflict("%s is at version %d, not %d", id, old.Version, *ifVersion).
			With("current_version", old.Version).With("current", s.view(old, DefaultFields)).
			WithHint("re-read it and confirm it should still be deleted")
	}
	l := s.leases[n]
	if l != nil && l.Holder != tx.actor.Name {
		return nil, leaseHeld(id, l).WithHint("wait until the lease is released or expires")
	}
	if kids := s.children[n]; len(kids) > 0 {
		return nil, model.Errf(model.CodeInUse, "%s has children: %s", id, strings.Join(tx.s.ids(kids), ", ")).
			With("children", tx.s.ids(kids)).
			WithHint("re-parent or delete them first, or " + CancelInsteadHint)
	}
	var open []uint32
	for _, x := range s.unblocks[n] {
		if !s.satisfied(x) {
			open = append(open, x)
		}
	}
	if len(open) > 0 {
		return nil, model.Errf(model.CodeInUse, "open tickets depend on %s: %s", id, strings.Join(tx.s.ids(open), ", ")).
			With("dependents", tx.s.ids(open)).
			WithHint("remove the dependency or finish them first, or " + CancelInsteadHint)
	}
	// Every remaining dependent is done or cancelled; drop those edges and
	// any links into n (links carry no scheduling meaning, so they never
	// block a delete).
	for i := 1; i < len(s.tickets); i++ {
		t := s.tickets[i]
		if t == nil || t.N == n {
			continue
		}
		dep := slices.Contains(t.DependsOn, n)
		into := func(l model.Link) bool { return l.URL == "" && l.Target == n } // URL links stay
		link := slices.ContainsFunc(t.Links, into)
		if !dep && !link {
			continue
		}
		nt := t.Clone()
		nt.DependsOn = slices.DeleteFunc(nt.DependsOn, func(d uint32) bool { return d == n })
		nt.Links = slices.DeleteFunc(nt.Links, into)
		if _, err := tx.commitTicket(t, nt); err != nil {
			return nil, err
		}
	}
	if l != nil {
		tx.setLease(n, nil)
		tx.emit(model.EvLeaseReleased, n, map[string]any{"holder": l.Holder, "reason": "deleted"})
	}
	objs := objects(s.attach[n])
	// Emitted before the removal, while the ticket's id still renders.
	tx.emit(model.EvTicketDeleted, n, map[string]any{"version": old.Version})
	tx.remove(old)
	return &DeleteResult{ID: id, Deleted: true, Objects: objs}, nil
}

// objects lists the stored objects of as, skipping any without one.
func objects(as []model.Attachment) []string {
	var out []string
	for _, a := range as {
		if a.Object != "" {
			out = append(out, a.Object)
		}
	}
	return out
}

// DeleteComment permanently removes comment id from ticket n. Its author
// (write scope) or an admin may; the check is one lookup in the comment
// index. The comment.added event stays in the log; the id is never reused.
func (tx *Tx) DeleteComment(n uint32, id uint64) (*DeleteResult, error) {
	s := tx.s
	if !tx.actor.Can(model.ScopeWrite) {
		return nil, model.Forbidden("deleting a comment needs write scope").WithHint(OwnCommentHint)
	}
	if _, err := tx.mustTicket(n); err != nil {
		return nil, err
	}
	if !s.commentOn(n, id) {
		return nil, model.NotFound("comment %d not found on %s", id, tx.s.id(n))
	}
	if !tx.actor.Can(model.ScopeAdmin) && !s.commentBy(id, tx.actor.Name) {
		return nil, model.Forbidden("comment %d on %s is %s's", id, tx.s.id(n), s.commentAuthor(id)).WithHint(OwnCommentHint)
	}
	tx.setCommentOwner(id, 0, "")
	tx.delComs = append(tx.delComs, id)
	tx.emit(model.EvCommentDeleted, n, map[string]any{"comment": id})
	return &DeleteResult{ID: tx.s.id(n), Comment: id, Deleted: true}, nil
}

// --- workspace configuration (admin) --------------------------------------

type StatusInput struct {
	ID            uint16 `json:"id,omitempty"`
	Name          string `json:"name"`
	Category      string `json:"category" enum:"todo,active,done,cancelled"`
	Position      int    `json:"position"`
	SatisfiesDeps bool   `json:"satisfies_deps,omitempty"`
}

// SetStatuses replaces the workspace's status list. Existing statuses are
// matched by id (or by name when id is omitted); a status still used by a
// ticket or lease cannot be removed.
func (tx *Tx) SetStatuses(in []StatusInput) ([]model.Status, error) {
	s := tx.s
	if len(in) == 0 || len(in) > 64 {
		return nil, model.Invalid("provide 1-64 statuses")
	}
	var maxID uint16
	for id := range s.statuses {
		maxID = max(maxID, id)
	}
	seen := map[string]bool{}
	keep := map[uint16]bool{}
	out := make([]model.Status, 0, len(in))
	hasCat := [4]bool{}
	for _, si := range in {
		name := strings.TrimSpace(si.Name)
		if err := validStatusName(name); err != nil {
			return nil, err
		}
		if seen[name] {
			return nil, model.Invalid("duplicate status %q", name)
		}
		seen[name] = true
		cat, err := model.ParseCategory(si.Category)
		if err != nil {
			return nil, err
		}
		id := si.ID
		if id == 0 {
			if existing, ok := s.statusByName[name]; ok {
				id = existing
			} else {
				maxID++
				id = maxID
			}
		} else if _, ok := s.statuses[id]; !ok {
			return nil, model.Invalid("status id %d does not exist; omit id to create", id)
		}
		if keep[id] {
			return nil, model.Invalid("status id %d listed twice", id)
		}
		keep[id] = true
		hasCat[cat] = true
		out = append(out, model.Status{ID: id, Name: name, Category: cat, Position: si.Position, SatisfiesDeps: si.SatisfiesDeps})
	}
	if !hasCat[model.Todo] || !hasCat[model.Done] {
		return nil, model.Invalid("need at least one todo and one done status")
	}
	for id := range s.statuses {
		if keep[id] {
			continue
		}
		if b := s.byStatus[id]; b != nil && !b.IsEmpty() {
			return nil, model.Invalid("status %q is in use by %d tickets", s.statusName(id), b.GetCardinality()).
				WithHint("move those tickets first")
		}
		for _, l := range s.leases {
			if l.StatusID == id {
				return nil, model.Invalid("status %q has active leases", s.statusName(id))
			}
		}
	}
	if !keep[s.settings.ReadyStatusID] {
		return nil, model.Invalid("cannot remove the ready status %q", s.statusName(s.settings.ReadyStatusID)).
			WithHint("change settings.ready_status first")
	}
	for _, st := range out {
		if st.ID == s.settings.ReadyStatusID && st.Category != model.Todo {
			return nil, model.Invalid("ready status %q must stay in the todo category", st.Name).
				WithHint("change settings.ready_status first")
		}
	}
	prev := s.statusList()
	s.setStatuses(out)
	s.rebuildIndexes()
	tx.undo = append(tx.undo, func() { s.setStatuses(prev); s.rebuildIndexes() })
	tx.statuses = true
	tx.emit(model.EvStatusesSet, 0, map[string]any{"statuses": out})
	return s.statusList(), nil
}

func validStatusName(n string) error {
	if n == "" || len(n) > 32 {
		return model.Invalid("status name must be 1-32 characters")
	}
	for _, r := range n {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return model.Invalid("status %q: use a-z 0-9 _ -", n)
		}
	}
	return nil
}

// statusList returns statuses in display order.
func (s *State) statusList() []model.Status {
	out := make([]model.Status, len(s.order))
	for i, id := range s.order {
		out[i] = s.statuses[id]
	}
	return out
}

// --- projects (admin) -------------------------------------------------------

// MaxProjects bounds a workspace's projects; MaxProjectName a name's length.
const (
	MaxProjects    = 100
	MaxProjectName = 64
)

// ProjectInput creates a project.
type ProjectInput struct {
	Prefix string `json:"prefix" jsonschema:"ticket id prefix: a letter, then letters or digits, at most 10 (e.g. AUTH); case-insensitive"`
	Name   string `json:"name"`
}

// ProjectPatch changes a project. The prefix can change only while the
// project has issued no ticket ids.
type ProjectPatch struct {
	Prefix *string `json:"prefix,omitempty"`
	Name   *string `json:"name,omitempty"`
}

// ProjectView is a project on the wire.
type ProjectView struct {
	ID     uint16 `json:"id"`
	Prefix string `json:"prefix"`
	Name   string `json:"name"`
}

func projectView(p *model.Project) ProjectView {
	return ProjectView{ID: p.ID, Prefix: p.Prefix, Name: p.Name}
}

func validPrefix(p string) error {
	if !model.ValidPrefix(p) {
		return model.Invalid("prefix %q must be a letter then letters or digits, at most %d", p, model.MaxPrefix).
			WithHint("e.g. AUTH, OPS, WEB2")
	}
	return nil
}

func validProjectName(n string) (string, error) {
	n = strings.TrimSpace(n)
	if n == "" || utf8.RuneCountInString(n) > MaxProjectName {
		return "", model.Invalid("project name must be 1-%d characters", MaxProjectName)
	}
	// The MCP server instructions and tool descriptions render the name,
	// so it is display text (T-212).
	if err := model.CheckDisplayName("project name", n); err != nil {
		return "", err
	}
	return n, nil
}

func (tx *Tx) prefixFree(prefix string) error {
	if id, ok := tx.s.projectByPrefix[prefix]; ok {
		return model.Invalid("prefix %s is taken by project %q", prefix, tx.s.projects[id].Name)
	}
	return nil
}

// issued reports whether p has ever issued a ticket id. Ids are never
// reused, so such a project's prefix is fixed and it can't be deleted.
func issued(p *model.Project) bool { return p.NextNum > 1 }

// CreateProject adds a project. Its id is one past the highest live id.
func (tx *Tx) CreateProject(in *ProjectInput) (*ProjectView, error) {
	s := tx.s
	prefix := model.NormalizePrefix(in.Prefix)
	if err := validPrefix(prefix); err != nil {
		return nil, err
	}
	name, err := validProjectName(in.Name)
	if err != nil {
		return nil, err
	}
	if err := tx.prefixFree(prefix); err != nil {
		return nil, err
	}
	if len(s.projectList()) >= MaxProjects {
		return nil, model.Invalid("a workspace has at most %d projects", MaxProjects)
	}
	p := &model.Project{ID: uint16(len(s.projects)), Name: name, Prefix: prefix, NextNum: 1}
	if p.ID == 0 {
		p.ID = 1
	}
	tx.setProject(p.ID, p)
	tx.emit(model.EvProjectCreated, 0, map[string]any{"id": p.ID, "name": p.Name, "prefix": p.Prefix})
	v := projectView(p)
	return &v, nil
}

// UpdateProject renames a project, or changes its prefix while it has issued
// no ids. An unchanged patch is a no-op with no event.
func (tx *Tx) UpdateProject(prefix string, in *ProjectPatch) (*ProjectView, error) {
	s := tx.s
	p, err := s.lookupProject(prefix)
	if err != nil {
		return nil, err
	}
	np := *p
	changed := map[string]any{"id": p.ID}
	if in.Name != nil {
		if np.Name, err = validProjectName(*in.Name); err != nil {
			return nil, err
		}
		if np.Name != p.Name {
			changed["name"] = np.Name
		}
	}
	if in.Prefix != nil {
		np.Prefix = model.NormalizePrefix(*in.Prefix)
		if err := validPrefix(np.Prefix); err != nil {
			return nil, err
		}
		if np.Prefix != p.Prefix {
			if issued(p) {
				return nil, model.Invalid("%s has issued ticket ids, so its prefix is fixed", p.Prefix).
					WithHint("ids are never reused or renamed; the project's name can change")
			}
			if err := tx.prefixFree(np.Prefix); err != nil {
				return nil, err
			}
			changed["prefix"] = np.Prefix
		}
	}
	if len(changed) > 1 {
		tx.setProject(p.ID, &np)
		tx.emit(model.EvProjectUpdated, 0, changed)
	}
	v := projectView(s.project(p.ID))
	return &v, nil
}

// DeleteProject removes a project created by mistake: one that has issued no
// ticket ids, and not the workspace's last. A project with history stays.
func (tx *Tx) DeleteProject(prefix string) error {
	s := tx.s
	p, err := s.lookupProject(prefix)
	if err != nil {
		return err
	}
	if issued(p) {
		return model.Errf(model.CodeInUse, "%s has issued ticket ids", p.Prefix).
			WithHint("a project with history stays; cancel its tickets instead")
	}
	if len(s.projectList()) == 1 {
		return model.Errf(model.CodeInUse, "%s is the workspace's only project", p.Prefix).
			WithHint("change its prefix or name instead")
	}
	tx.setProject(p.ID, nil)
	tx.emit(model.EvProjectDeleted, 0, map[string]any{"id": p.ID, "prefix": p.Prefix})
	return nil
}

// CreateLabels pre-registers labels (needed under strict mode).
func (tx *Tx) CreateLabels(names []string) ([]string, error) {
	var created []string
	for _, raw := range names {
		l := NormalizeLabel(raw)
		if err := validLabelName(l); err != nil {
			return nil, err
		}
		if _, ok := tx.s.labelByName[l]; ok {
			continue
		}
		tx.intern(l)
		created = append(created, l)
	}
	if len(created) > 0 {
		tx.emit(model.EvLabelsCreated, 0, map[string]any{"labels": created})
	}
	return created, nil
}

type SettingsInput struct {
	StrictLabels *bool   `json:"strict_labels,omitempty"`
	ReadyStatus  *string `json:"ready_status,omitempty"`
}

type SettingsView struct {
	StrictLabels bool   `json:"strict_labels"`
	ReadyStatus  string `json:"ready_status"`
}

func (s *State) settingsView() SettingsView {
	return SettingsView{StrictLabels: s.settings.StrictLabels, ReadyStatus: s.statusName(s.settings.ReadyStatusID)}
}

func (tx *Tx) UpdateSettings(in *SettingsInput) (*SettingsView, error) {
	s := tx.s
	next := s.settings
	if in.StrictLabels != nil {
		next.StrictLabels = *in.StrictLabels
	}
	if in.ReadyStatus != nil {
		st, err := s.lookupStatus(*in.ReadyStatus)
		if err != nil {
			return nil, err
		}
		if st.Category != model.Todo {
			return nil, model.Invalid("ready status must be in the todo category")
		}
		next.ReadyStatusID = st.ID
	}
	prev := s.settings
	s.settings = next
	tx.undo = append(tx.undo, func() { s.settings = prev })
	tx.settings = true
	v := s.settingsView()
	tx.emit(model.EvSettingsUpdated, 0, map[string]any{
		"strict_labels": next.StrictLabels, "ready_status": v.ReadyStatus, "ready_status_id": next.ReadyStatusID,
	})
	return &v, nil
}
