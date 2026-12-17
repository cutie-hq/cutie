// Package importer brings tickets from another board or tracker into one
// project of a cutie workspace through the public API (POST /v1/batch).
//
// A converter (cutie's own JSON lines today; CSV, GitHub, Jira and Linear
// later) turns its source into Records; Run does the rest: mapping,
// numbering, ordering, chunking, resume and the report. Ticket numbers are
// kept: each ticket is created with its source number (an admin-only create
// field), in ascending order, so every destination id is known up front.
package importer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cutie-hq/cutie/internal/client"
	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/model"
)

// Record is one source ticket, as a converter produces it.
type Record struct {
	ID        string // source id, unique in the source; what references name
	Num       uint32 // the number the ticket keeps
	Project   string // source project key; one import takes one project
	Title     string
	Body      string
	Status    string // source status name
	Category  string // optional: todo, active, done or cancelled, the status fallback
	Priority  *int
	Assignee  string
	Reporter  string
	Labels    []string
	Parent    string   // source id
	DependsOn []string // source ids
	Links     []Link
	Meta      json.RawMessage // a JSON object, or empty
	CreatedAt time.Time
	Comments  []Comment
	// Attachments counts the source's attachments, which are not imported.
	Attachments int
}

// Link is a ticket link (ID, a source id) or a URL link.
type Link struct {
	Type, ID, URL string
}

// Comment is one source comment, oldest first.
type Comment struct {
	Author, Body string
	Outcome      string // passed or failed: the source's stage result
	CreatedAt    time.Time
}

// Options configure Run.
type Options struct {
	Source    string            // the meta.import source, e.g. "cutie"
	Project   string            // destination project prefix
	MapStatus map[string]string // source status → destination status
	MapUser   map[string]string // source person → member, or "-" to unassign
	DryRun    bool
	// Command is how the hint for a missing project starts: "qt" when
	// empty, "qt --global" when --global picked the destination.
	Command string
	// MaxOps and MaxBytes bound one batch (0: the server's 500 ops, and
	// 3 MiB under its 4 MiB body cap).
	MaxOps, MaxBytes int
}

const (
	defaultMaxOps   = 500 // engine.MaxBatchOps
	defaultMaxBytes = 3 << 20
)

// Vocabulary is what Run reads of GET /v1/vocabulary.
type Vocabulary struct {
	Projects []struct {
		Prefix string `json:"prefix"`
	} `json:"projects"`
	Statuses []struct {
		Name     string `json:"name"`
		Category string `json:"category"`
	} `json:"statuses"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
	Settings struct {
		StrictLabels bool   `json:"strict_labels"`
		ReadyStatus  string `json:"ready_status"`
	} `json:"settings"`
	Members []string `json:"members"`
}

// Existing is a ticket already in the destination project: its number and
// the meta.import it was created with, if any.
type Existing struct {
	Num    uint32
	Import *Provenance
}

// Provenance is meta.import: where an imported ticket came from. Source,
// ID and CreatedAt identify it, so a re-run skips it.
type Provenance struct {
	Source    string `json:"source"`
	ID        string `json:"id"`
	CreatedAt string `json:"created_at,omitempty"`
}

func (p Provenance) key() string { return p.Source + "\x00" + p.ID + "\x00" + p.CreatedAt }

// Dest is the workspace an import writes to.
type Dest interface {
	Vocabulary(ctx context.Context) (*Vocabulary, error)
	Existing(ctx context.Context, project string) ([]Existing, error)
	Batch(ctx context.Context, ops []json.RawMessage) error
}

// Report is what an import did, or with DryRun would do.
type Report struct {
	DryRun      bool
	Project     string
	Created     []uint32 // numbers created (to create, on a dry run)
	Skipped     int      // already imported by an earlier run
	Comments    int
	Batches     int
	Statuses    []Mapping
	Users       []Mapping
	Dropped     []string // references left out, one line each
	Attachments int      // attachments not imported
}

// Mapping is one source value's destination and how many tickets use it.
type Mapping struct {
	From, To string // To "" = unmapped, so unassigned; "-" = unassigned on purpose
	Count    int
	Why      string // for an unassigned person: why
}

// Write prints the report: one summary line, then the mappings and
// anything left out.
func (r *Report) Write(w io.Writer) {
	verb := "imported"
	if r.DryRun {
		verb = "would import"
	}
	fmt.Fprintf(w, "%s %d tickets", verb, len(r.Created))
	if len(r.Created) > 0 {
		fmt.Fprintf(w, " (%s-%d..%s-%d)", r.Project, r.Created[0], r.Project, r.Created[len(r.Created)-1])
	}
	batches := "batches"
	if r.Batches == 1 {
		batches = "batch"
	}
	fmt.Fprintf(w, ", %d comments in %d %s", r.Comments, r.Batches, batches)
	if r.Skipped > 0 {
		fmt.Fprintf(w, "; skipped %d already imported", r.Skipped)
	}
	fmt.Fprintln(w)
	if r.DryRun {
		for _, m := range r.Statuses {
			fmt.Fprintf(w, "status %s → %s (%d)\n", m.From, m.To, m.Count)
		}
		for _, m := range r.Users {
			if m.To != "" {
				fmt.Fprintf(w, "user %s → %s (%d)\n", m.From, m.To, m.Count)
			}
		}
	}
	for _, m := range r.Users {
		if m.To == "" {
			fmt.Fprintf(w, "unassigned: %s (%d tickets): %s\n", m.From, m.Count, m.Why)
		}
	}
	for _, d := range r.Dropped {
		fmt.Fprintf(w, "left out: %s\n", d)
	}
	if r.Attachments > 0 {
		fmt.Fprintf(w, "not imported: %d attachments (the source has their metadata only)\n", r.Attachments)
	}
}

// Run imports recs into the destination project: every check first, so a
// refusal writes nothing, then the batches in ascending number order. A
// failure partway leaves the lower numbers imported; running it again
// skips them (by meta.import) and carries on.
func Run(ctx context.Context, d Dest, recs []Record, o Options) (*Report, error) {
	if len(recs) == 0 {
		return nil, errors.New("nothing to import")
	}
	if o.MaxOps <= 0 {
		o.MaxOps = defaultMaxOps
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = defaultMaxBytes
	}
	recs = slices.Clone(recs)
	slices.SortStableFunc(recs, func(a, b Record) int { return int(a.Num) - int(b.Num) })
	if err := checkSource(recs); err != nil {
		return nil, err
	}
	voc, err := d.Vocabulary(ctx)
	if err != nil {
		return nil, err
	}
	prefix := ""
	for _, p := range voc.Projects {
		if strings.EqualFold(p.Prefix, o.Project) {
			prefix = p.Prefix
		}
	}
	if prefix == "" {
		names := make([]string, len(voc.Projects))
		for i, p := range voc.Projects {
			names[i] = p.Prefix
		}
		has := strings.Join(names, ", ")
		if has == "" {
			has = "none"
		}
		qt := o.Command
		if qt == "" {
			qt = "qt"
		}
		return nil, fmt.Errorf("no project %q in the destination (it has %s): create it first, e.g. %s project add %s <name>", o.Project, has, qt, model.NormalizePrefix(o.Project))
	}
	r := &Report{DryRun: o.DryRun, Project: prefix}
	status, err := mapStatuses(recs, voc, o.MapStatus, r)
	if err != nil {
		return nil, err
	}
	user, err := mapUsers(recs, voc, o.MapUser, r)
	if err != nil {
		return nil, err
	}
	if err := checkLabels(recs, voc); err != nil {
		return nil, err
	}
	if err := checkCycles(recs); err != nil {
		return nil, err
	}

	existing, err := d.Existing(ctx, prefix)
	if err != nil {
		return nil, err
	}
	done := map[string]bool{}
	var highest uint32
	for _, e := range existing {
		highest = max(highest, e.Num)
		if e.Import != nil {
			done[e.Import.key()] = true
		}
	}
	byID := map[string]*Record{}
	todo := map[string]bool{} // source ids still to create
	var conflicts []string
	for i := range recs {
		rec := &recs[i]
		byID[rec.ID] = rec
		r.Attachments += rec.Attachments
		if done[provenance(o.Source, rec).key()] {
			r.Skipped++
			continue
		}
		todo[rec.ID] = true
		if rec.Num <= highest {
			conflicts = append(conflicts, rec.ID)
		}
	}
	if len(conflicts) > 0 {
		return nil, fmt.Errorf("%s already has tickets up to %s-%d, and numbers are kept: %s would collide; import into an empty project, or one whose tickets are all below %s",
			prefix, prefix, highest, list(conflicts), conflicts[0])
	}

	p := &planner{o: o, prefix: prefix, byID: byID, todo: todo, status: status, user: user, r: r}
	batches, owners, err := p.plan(recs)
	if err != nil {
		return nil, err
	}
	r.Batches = len(batches)
	if o.DryRun {
		return r, nil
	}
	imported := 0
	for i, b := range batches {
		if err := d.Batch(ctx, b); err != nil {
			return nil, p.batchError(err, i, len(batches), owners[i], imported, recs)
		}
		imported += countCreates(owners[i])
	}
	return r, nil
}

// checkSource refuses records a single import can't keep: several
// projects, a missing, repeated or too large number, or a repeated id.
func checkSource(recs []Record) error {
	projects := map[string]bool{}
	ids := map[string]bool{}
	var dup, big []string
	for i, rec := range recs {
		projects[rec.Project] = true
		if rec.Num == 0 {
			return fmt.Errorf("%s has no ticket number", rec.ID)
		}
		if rec.Num > engine.MaxNum {
			big = append(big, rec.ID)
		}
		if ids[rec.ID] || (i > 0 && recs[i-1].Num == rec.Num) {
			dup = append(dup, rec.ID)
		}
		ids[rec.ID] = true
	}
	if len(projects) > 1 {
		ps := slices.Sorted(maps.Keys(projects))
		return fmt.Errorf("the source holds tickets of %d projects (%s): import one project at a time (qt export --project %s writes one)", len(ps), strings.Join(ps, ", "), ps[0])
	}
	if len(dup) > 0 {
		return fmt.Errorf("ticket numbers repeat in the source: %s", list(dup))
	}
	if len(big) > 0 {
		return fmt.Errorf("ticket numbers above %d can't be kept: %s", engine.MaxNum, list(big))
	}
	return nil
}

func mapStatuses(recs []Record, voc *Vocabulary, flags map[string]string, r *Report) (map[string]string, error) {
	find := func(name string) string {
		for _, s := range voc.Statuses {
			if strings.EqualFold(s.Name, name) {
				return s.Name
			}
		}
		return ""
	}
	byCat := map[string][]string{}
	var names []string
	for _, s := range voc.Statuses {
		byCat[s.Category] = append(byCat[s.Category], s.Name)
		names = append(names, s.Name)
	}
	out := map[string]string{}
	count := map[string]int{}
	var unknown []string
	for i := range recs {
		rec := &recs[i]
		key := statusKey(rec)
		count[key]++
		if _, ok := out[key]; ok {
			continue
		}
		var to string
		if f, ok := flags[key]; ok {
			if to = find(f); to == "" {
				return nil, fmt.Errorf("--map-status %s=%s: no status %q in the destination (it has %s)", key, f, f, strings.Join(names, ", "))
			}
		} else if rec.Status == "" && rec.Category == "" {
			to = voc.Settings.ReadyStatus // none given: where a new ticket goes
		} else if to = find(rec.Status); to == "" && len(byCat[rec.Category]) == 1 {
			to = byCat[rec.Category][0]
		}
		if to == "" {
			unknown = append(unknown, key)
			out[key] = ""
			continue
		}
		out[key] = to
	}
	if len(unknown) > 0 {
		hint := "map each with --map-status <source>=<destination>"
		if slices.ContainsFunc(unknown, func(k string) bool { return strings.HasPrefix(k, "(") }) {
			hint += "; a ticket with a category but no status maps by the category in brackets, e.g. --map-status '(done)=<status>'"
		}
		return nil, fmt.Errorf("no destination status for %s (it has %s): %s", strings.Join(unknown, ", "), strings.Join(names, ", "), hint)
	}
	for _, from := range slices.Sorted(maps.Keys(out)) {
		r.Statuses = append(r.Statuses, Mapping{From: from, To: out[from], Count: count[from]})
	}
	return out, nil
}

// statusKey names a record's source status for the mapping: its status,
// else its category in brackets, else "(none)".
func statusKey(rec *Record) string {
	switch {
	case rec.Status != "":
		return rec.Status
	case rec.Category != "":
		return "(" + rec.Category + ")"
	}
	return "(none)"
}

func mapUsers(recs []Record, voc *Vocabulary, flags map[string]string, r *Report) (map[string]string, error) {
	members := map[string]bool{}
	for _, m := range voc.Members {
		members[m] = true
	}
	for from, to := range flags {
		if to != "-" && !members[to] {
			return nil, fmt.Errorf("--map-user %s=%s: %s is not a member of the destination (members: %s; - unassigns)", from, to, to, strings.Join(voc.Members, ", "))
		}
	}
	out := map[string]string{}
	count := map[string]int{}
	for _, rec := range recs {
		if rec.Assignee != "" {
			count[rec.Assignee]++
		}
	}
	for _, from := range slices.Sorted(maps.Keys(count)) {
		m := Mapping{From: from, Count: count[from]}
		switch to, ok := flags[from]; {
		case ok:
			m.To = to
		case members[from]:
			m.To = from
		default:
			m.Why = "not a member of the destination; map with --map-user " + from + "=<member>"
		}
		out[from] = m.To
		r.Users = append(r.Users, m)
	}
	return out, nil
}

// checkLabels refuses labels a strict-labels destination doesn't know.
func checkLabels(recs []Record, voc *Vocabulary) error {
	if !voc.Settings.StrictLabels {
		return nil
	}
	known := map[string]bool{}
	for _, l := range voc.Labels {
		known[l.Name] = true
	}
	unknown := map[string]bool{}
	for _, rec := range recs {
		for _, l := range rec.Labels {
			if l = engine.NormalizeLabel(l); !known[l] {
				unknown[l] = true
			}
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("the destination has strict labels and lacks %s: an admin creates them first (qt label add)",
			strings.Join(slices.Sorted(maps.Keys(unknown)), ", "))
	}
	return nil
}

// checkCycles refuses a source whose depends_on or parent edges loop,
// naming every loop.
func checkCycles(recs []Record) error {
	byID := map[string]*Record{}
	for i := range recs {
		byID[recs[i].ID] = &recs[i]
	}
	var loops []string
	find := func(what string, next func(*Record) []string) {
		const (
			fresh = iota
			open
			closed
		)
		state := map[string]int{}
		var path []string
		var visit func(id string)
		visit = func(id string) {
			state[id] = open
			path = append(path, id)
			for _, to := range next(byID[id]) {
				if byID[to] == nil || to == id {
					continue
				}
				switch state[to] {
				case fresh:
					visit(to)
				case open:
					i := slices.Index(path, to)
					loops = append(loops, what+" "+strings.Join(append(slices.Clone(path[i:]), to), " → "))
				}
			}
			path = path[:len(path)-1]
			state[id] = closed
		}
		for _, rec := range recs {
			if state[rec.ID] == fresh {
				visit(rec.ID)
			}
		}
	}
	find("depends_on", func(r *Record) []string { return r.DependsOn })
	find("parent", func(r *Record) []string {
		if r.Parent == "" {
			return nil
		}
		return []string{r.Parent}
	})
	if len(loops) > 0 {
		return fmt.Errorf("the source has loops, which cutie refuses; break them in the source first: %s", strings.Join(loops, "; "))
	}
	return nil
}

func provenance(source string, rec *Record) Provenance {
	p := Provenance{Source: source, ID: rec.ID}
	if !rec.CreatedAt.IsZero() {
		p.CreatedAt = rec.CreatedAt.UTC().Format(time.RFC3339Nano)
	}
	return p
}

// list joins ids, eliding past ten.
func list(ids []string) string {
	if len(ids) > 10 {
		return strings.Join(ids[:10], ", ") + fmt.Sprintf(" and %d more", len(ids)-10)
	}
	return strings.Join(ids, ", ")
}

// planner turns records into batches of ops.
type planner struct {
	o      Options
	prefix string
	byID   map[string]*Record
	todo   map[string]bool
	status map[string]string
	user   map[string]string
	r      *Report
}

func (p *planner) dest(rec *Record) string { return fmt.Sprintf("%s-%d", p.prefix, rec.Num) }

// The ops, as the batch API takes them.
type (
	linkOp struct {
		Type string `json:"type"`
		ID   string `json:"id,omitempty"`
		URL  string `json:"url,omitempty"`
	}
	createOp struct {
		Op        string          `json:"op"`
		Project   string          `json:"project"`
		Num       uint32          `json:"num"`
		Title     string          `json:"title"`
		Body      string          `json:"body,omitempty"`
		Status    string          `json:"status"`
		Assignee  string          `json:"assignee,omitempty"`
		Priority  *int            `json:"priority,omitempty"`
		Labels    []string        `json:"labels,omitempty"`
		Parent    string          `json:"parent,omitempty"`
		DependsOn []string        `json:"depends_on,omitempty"`
		Links     []linkOp        `json:"links,omitempty"`
		Meta      json.RawMessage `json:"meta"`
		Reporter  string          `json:"reporter,omitempty"`
		CreatedAt *time.Time      `json:"created_at,omitempty"`
	}
	updateOp struct {
		Op        string   `json:"op"`
		ID        string   `json:"id"`
		Parent    string   `json:"parent,omitempty"`
		DependsOn []string `json:"add_depends_on,omitempty"`
		Links     []linkOp `json:"add_links,omitempty"`
	}
	commentOp struct {
		Op        string     `json:"op"`
		ID        string     `json:"id"`
		Body      string     `json:"body"`
		Author    string     `json:"author,omitempty"`
		CreatedAt *time.Time `json:"created_at,omitempty"`
	}
)

// plan builds the batches, and for each op the source id it belongs to
// ("" for none). A ticket's group (its create, the edges of lower-numbered
// tickets that point at it, its comments) never splits across batches.
func (p *planner) plan(recs []Record) (batches [][]json.RawMessage, owners [][]string, err error) {
	// deferred[target] holds the update ops of tickets that reference a
	// higher-numbered target: added once the target exists.
	deferred := map[string][]*updateOp{}
	creates := map[string]*createOp{}
	for i := range recs {
		rec := &recs[i]
		c := &createOp{Op: "create", Project: p.prefix, Num: rec.Num, Title: rec.Title, Body: rec.Body,
			Status: p.status[statusKey(rec)], Assignee: p.user[rec.Assignee], Priority: rec.Priority, Labels: rec.Labels,
			Reporter: p.person(rec.Reporter), CreatedAt: timePtr(rec.CreatedAt)}
		up := &updateOp{Op: "update", ID: p.dest(rec)}
		// ref resolves a reference: inline when the target is lower (it
		// exists by then), deferred to the target's group when higher,
		// left out (and reported) when it isn't in the source.
		ref := func(what, to string) (string, bool) {
			t := p.byID[to]
			switch {
			case t == nil:
				p.r.Dropped = append(p.r.Dropped, fmt.Sprintf("%s %s %s (not in the source)", rec.ID, what, to))
				return "", false
			case t == rec:
				p.r.Dropped = append(p.r.Dropped, fmt.Sprintf("%s %s itself", rec.ID, what))
				return "", false
			case t.Num > rec.Num:
				if len(deferred[t.ID]) == 0 || deferred[t.ID][len(deferred[t.ID])-1] != up {
					deferred[t.ID] = append(deferred[t.ID], up)
				}
				return p.dest(t), false
			}
			return p.dest(t), true
		}
		if rec.Parent != "" {
			if id, now := ref("parent", rec.Parent); now {
				c.Parent = id
			} else if id != "" {
				up.Parent = id
			}
		}
		for _, dep := range rec.DependsOn {
			if id, now := ref("depends_on", dep); now {
				c.DependsOn = append(c.DependsOn, id)
			} else if id != "" {
				up.DependsOn = append(up.DependsOn, id)
			}
		}
		for _, l := range rec.Links {
			if l.URL != "" {
				c.Links = append(c.Links, linkOp{Type: l.Type, URL: l.URL})
			} else if id, now := ref("link "+l.Type, l.ID); now {
				c.Links = append(c.Links, linkOp{Type: l.Type, ID: id})
			} else if id != "" {
				up.Links = append(up.Links, linkOp{Type: l.Type, ID: id})
			}
		}
		if c.Meta, err = withProvenance(rec.Meta, provenance(p.o.Source, rec)); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", rec.ID, err)
		}
		creates[rec.ID] = c
	}

	var cur []json.RawMessage
	var curOwners []string
	size := 0
	flush := func() {
		if len(cur) > 0 {
			batches, owners = append(batches, cur), append(owners, curOwners)
			cur, curOwners, size = nil, nil, 0
		}
	}
	// big lists what the server would refuse for its size, and bad what it
	// would refuse otherwise, so that is refused here, before any batch,
	// rather than partway.
	var big, bad []string
	now := time.Now()
	attributed := func(what, who string, at time.Time) {
		if err := engine.CheckAttribution(who, timePtr(at), now); err != nil {
			msg := err.Error()
			if me := (*model.Error)(nil); errors.As(err, &me) {
				msg = me.Message
			}
			bad = append(bad, fmt.Sprintf("%s (%s)", what, msg))
		}
	}
	for i := range recs {
		rec := &recs[i]
		if !p.todo[rec.ID] {
			continue
		}
		c := creates[rec.ID]
		if strings.TrimSpace(c.Title) == "" {
			bad = append(bad, fmt.Sprintf("%s's title (blank)", rec.ID))
		}
		attributed(rec.ID+"'s reporter or created_at", c.Reporter, rec.CreatedAt)
		if utf8.RuneCountInString(c.Title) > engine.MaxTitle {
			big = append(big, fmt.Sprintf("%s's title (over %d characters)", rec.ID, engine.MaxTitle))
		}
		if len(c.Body) > engine.MaxBody {
			big = append(big, fmt.Sprintf("%s's body (over %d bytes)", rec.ID, engine.MaxBody))
		}
		if len(c.Meta) > engine.MaxMeta {
			big = append(big, fmt.Sprintf("%s's meta with meta.import (over %d bytes)", rec.ID, engine.MaxMeta))
		}
		group := []any{c}
		for _, u := range deferred[rec.ID] {
			// One update per referrer and target: only this target's edges.
			group = append(group, onlyTarget(u, p.dest(rec)))
		}
		for j, cm := range rec.Comments {
			body := commentBody(cm)
			attributed(fmt.Sprintf("%s's comment %d author or created_at", rec.ID, j+1), p.person(cm.Author), cm.CreatedAt)
			if len(body) > engine.MaxComment {
				big = append(big, fmt.Sprintf("%s's comment %d (over %d bytes)", rec.ID, j+1, engine.MaxComment))
			}
			group = append(group, &commentOp{Op: "comment", ID: p.dest(rec), Body: body,
				Author: p.person(cm.Author), CreatedAt: timePtr(cm.CreatedAt)})
		}
		var enc []json.RawMessage
		bytes := 0
		for _, op := range group {
			b, err := json.Marshal(op)
			if err != nil {
				return nil, nil, err
			}
			enc = append(enc, b)
			bytes += len(b) + 1
		}
		if len(enc) > p.o.MaxOps || bytes > p.o.MaxBytes {
			return nil, nil, fmt.Errorf("%s is too big for one batch (%d ops, %d bytes, with its comments); the limit is %d ops and %d bytes", rec.ID, len(enc), bytes, p.o.MaxOps, p.o.MaxBytes)
		}
		if len(cur)+len(enc) > p.o.MaxOps || size+bytes > p.o.MaxBytes {
			flush()
		}
		cur = append(cur, enc...)
		size += bytes
		curOwners = append(curOwners, rec.ID)
		for range enc[1:] {
			curOwners = append(curOwners, "")
		}
		p.r.Created = append(p.r.Created, rec.Num)
		p.r.Comments += len(rec.Comments)
	}
	if len(big) > 0 {
		return nil, nil, fmt.Errorf("too large for cutie: %s; shorten them in the source", list(big))
	}
	if len(bad) > 0 {
		return nil, nil, fmt.Errorf("cutie refuses %s; fix them in the source", list(bad))
	}
	flush()
	return batches, owners, nil
}

// onlyTarget is u narrowed to its edges that point at target.
func onlyTarget(u *updateOp, target string) *updateOp {
	out := &updateOp{Op: "update", ID: u.ID}
	if u.Parent == target {
		out.Parent = target
	}
	if slices.Contains(u.DependsOn, target) {
		out.DependsOn = []string{target}
	}
	for _, l := range u.Links {
		if l.ID == target {
			out.Links = append(out.Links, l)
		}
	}
	return out
}

// commentBody is a comment's text as imported. The author and time travel
// as fields; a source outcome stays text, so it doesn't read as a fresh
// stage result.
func commentBody(c Comment) string {
	if c.Outcome != "" {
		return "Outcome: " + c.Outcome + "\n\n" + c.Body
	}
	return c.Body
}

// person is a historical name (a reporter or comment author) as imported:
// the member --map-user maps it to, else the name itself, which need not
// be a member.
func (p *planner) person(name string) string {
	if to := p.o.MapUser[name]; to != "" && to != "-" {
		return to
	}
	return name
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// withProvenance is the source meta with meta.import set (an earlier
// hop's import key is replaced).
func withProvenance(meta json.RawMessage, p Provenance) (json.RawMessage, error) {
	obj := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(meta)) > 0 && string(bytes.TrimSpace(meta)) != "null" {
		if err := json.Unmarshal(meta, &obj); err != nil {
			return nil, errors.New("meta must be a JSON object")
		}
	}
	b, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	obj["import"] = b
	return json.Marshal(obj)
}

func countCreates(owners []string) int {
	n := 0
	for _, o := range owners {
		if o != "" {
			n++
		}
	}
	return n
}

// batchError explains a failed batch: which source ticket, how far the
// import got, and how to resume.
func (p *planner) batchError(err error, i, n int, owners []string, imported int, recs []Record) error {
	var ae *client.Error
	at := ""
	if errors.As(err, &ae) {
		if idx, ok := ae.API.Extra["op_index"].(float64); ok && int(idx) < len(owners) {
			for j := int(idx); j >= 0; j-- {
				if owners[j] != "" {
					at = " at " + owners[j]
					break
				}
			}
		}
		if next, ok := ae.API.Extra["next_num"].(float64); ok {
			// A deleted ticket's number, invisible to the pre-flight check;
			// batches go in ascending order, so this is the first create of
			// the first batch and nothing was written.
			var below []string
			for _, rec := range recs {
				if p.todo[rec.ID] && float64(rec.Num) < next {
					below = append(below, rec.ID)
				}
			}
			return fmt.Errorf("%s's next number is %d (deleted tickets used the ones below it), and numbers are kept: %s would collide; nothing was imported",
				p.prefix, int(next), list(below))
		}
		if ae.API.Code == model.CodeForbidden {
			err = fmt.Errorf("%w; an import keeps ticket numbers, which needs an admin token", err)
		}
	}
	return fmt.Errorf("batch %d of %d failed%s: %w\n%d tickets imported before it; fix the cause if it is in the source, then run the same command again to resume", i+1, n, at, err, imported)
}

// ClientDest is a Dest over the HTTP API.
type ClientDest struct{ C *client.Client }

func (d ClientDest) Vocabulary(ctx context.Context) (*Vocabulary, error) {
	var v Vocabulary
	if err := d.C.Do(ctx, "GET", "/v1/vocabulary", nil, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

func (d ClientDest) Existing(ctx context.Context, project string) ([]Existing, error) {
	var buf bytes.Buffer
	if err := d.C.Download(ctx, "/v1/export?project="+url.QueryEscape(project), &buf); err != nil {
		return nil, err
	}
	var out []Existing
	dec := json.NewDecoder(&buf)
	for {
		var t struct {
			ID   string `json:"id"`
			Meta struct {
				Import json.RawMessage `json:"import"`
			} `json:"meta"`
		}
		if err := dec.Decode(&t); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("reading the destination's tickets: %w", err)
		}
		_, num, err := model.SplitID(t.ID)
		if err != nil {
			return nil, err
		}
		e := Existing{Num: num}
		// A meta.import of another shape is the team's own, not an import's.
		var p Provenance
		if json.Unmarshal(t.Meta.Import, &p) == nil && p.Source != "" {
			e.Import = &p
		}
		out = append(out, e)
	}
	return out, nil
}

func (d ClientDest) Batch(ctx context.Context, ops []json.RawMessage) error {
	return d.C.Do(ctx, "POST", "/v1/batch", map[string]any{"ops": ops}, nil)
}
