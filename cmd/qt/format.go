package main

// Text renderers for the commands that print a server response. Each takes
// the response exactly as the server sent it and decodes it into the
// server's own wire type; --json prints the response itself instead (see
// call). The text is terse and never depends on whether stdout is a
// terminal: agents read it too.

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/model"
)

// show renders one server response as text.
type show func(raw json.RawMessage) error

// as decodes raw into T, then prints it with f.
func as[T any](f func(io.Writer, *T)) show {
	return func(raw json.RawMessage) error {
		var v T
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		f(os.Stdout, &v)
		return nil
	}
}

const clock = "15:04:05"

func stamp(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

// ticketText is one ticket as get, claim and ls --fields print it: a header
// with whatever came back, one line per set relation, then body and
// comments. Absent fields print nothing.
func ticketText(w io.Writer, t *engine.View) {
	head := []string{t.ID}
	if t.Status != "" {
		head = append(head, "["+t.Status+"]")
	}
	if t.Priority != nil {
		head = append(head, fmt.Sprintf("p%d", *t.Priority))
	}
	if t.Version != 0 {
		head = append(head, fmt.Sprintf("v%d", t.Version))
	}
	if t.Ready {
		head = append(head, "ready")
	}
	line := strings.Join(head, " ")
	if t.Title != "" {
		line += "  " + t.Title
	}
	fmt.Fprintln(w, line)
	list := func(k string, v []string) {
		if len(v) > 0 {
			fmt.Fprintf(w, "%s: %s\n", k, strings.Join(v, ", "))
		}
	}
	list("labels", t.Labels)
	if t.Assignee != "" {
		fmt.Fprintf(w, "assignee: %s\n", t.Assignee)
	}
	if t.Reporter != "" {
		fmt.Fprintf(w, "reporter: %s\n", t.Reporter)
	}
	if l := t.Lease; l != nil {
		fmt.Fprintf(w, "lease: %s (%s) until %s\n", l.Holder, l.Status, l.ExpiresAt.Local().Format(clock))
	}
	if t.Parent != "" {
		fmt.Fprintf(w, "parent: %s\n", t.Parent)
	}
	if len(t.DependsOn) > 0 {
		s := strings.Join(t.DependsOn, ", ")
		if len(t.BlockedBy) > 0 {
			s += " (blocked by " + strings.Join(t.BlockedBy, ", ") + ")"
		}
		fmt.Fprintf(w, "depends on: %s\n", s)
	} else {
		list("blocked by", t.BlockedBy)
	}
	list("unblocks", t.Unblocks)
	list("children", t.Children)
	if len(t.Links) > 0 {
		ls := make([]string, len(t.Links))
		for i, l := range t.Links {
			ls[i] = l.Type + " " + cmp.Or(l.URL, l.Target)
		}
		list("links", ls)
	}
	if len(t.Meta) > 0 && string(t.Meta) != "null" {
		fmt.Fprintf(w, "meta: %s\n", t.Meta)
	}
	var when []string
	if t.CreatedAt != nil {
		when = append(when, "created "+stamp(*t.CreatedAt))
	}
	if t.UpdatedAt != nil {
		when = append(when, "updated "+stamp(*t.UpdatedAt))
	}
	if len(when) > 0 {
		fmt.Fprintln(w, strings.Join(when, " · "))
	}
	if t.Body != "" {
		fmt.Fprintf(w, "\n%s\n", strings.TrimRight(t.Body, "\n"))
	}
	if len(t.Comments) > 0 {
		fmt.Fprintln(w, "\ncomments:")
		for _, c := range t.Comments {
			if c.Outcome != "" {
				fmt.Fprintf(w, "#%d %s %s outcome %s\n", c.ID, c.Author, stamp(c.CreatedAt), c.Outcome)
			} else {
				fmt.Fprintf(w, "#%d %s %s\n", c.ID, c.Author, stamp(c.CreatedAt))
			}
			for _, l := range strings.Split(strings.TrimRight(c.Body, "\n"), "\n") {
				fmt.Fprintf(w, "  %s\n", l)
			}
		}
	}
	if len(t.Attachments) > 0 {
		fmt.Fprintln(w, "\nattachments:")
		for _, a := range t.Attachments {
			fmt.Fprintln(w, attachmentLine(a))
		}
	}
}

// attachmentLine is one attachment, as qt get and qt attachment ls print it.
func attachmentLine(a model.Attachment) string {
	return fmt.Sprintf("#%d %s (%s, %s) %s %s", a.ID, a.Name, byteSize(a.Size), a.ContentType, a.Author, stamp(a.CreatedAt))
}

// byteSize renders n bytes as B, KiB or MiB.
func byteSize(n int64) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
}

// ticketsText prints tickets one block each, with a blank line between
// them unless every block is a single line.
func ticketsText(w io.Writer, ts []engine.View) {
	blocks := make([]string, len(ts))
	sep := "\n"
	for i := range ts {
		var b strings.Builder
		ticketText(&b, &ts[i])
		blocks[i] = b.String()
		if strings.Count(blocks[i], "\n") > 1 {
			sep = "\n\n"
		}
	}
	for i := range blocks {
		blocks[i] = strings.TrimSuffix(blocks[i], "\n")
	}
	if len(blocks) > 0 {
		fmt.Fprint(w, strings.Join(blocks, sep)+"\n")
	}
}

func claimText(w io.Writer, r *engine.ClaimResult) {
	if r.Ticket == nil {
		fmt.Fprintln(w, "nothing to claim")
		return
	}
	ticketText(w, r.Ticket)
}

// claimIDsText: the leased tickets, or why none were (exit 0 either way).
func claimIDsText(w io.Writer, r *engine.ClaimIDsResult) {
	if len(r.Why) > 0 {
		fmt.Fprintln(w, "not claimed (nothing leased):")
		ids := make([]string, 0, len(r.Why))
		for id := range r.Why {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			fmt.Fprintf(w, "  %s: %s\n", id, r.Why[id])
		}
		return
	}
	ticketsText(w, r.Tickets)
}

func unblockedText(w io.Writer, r *engine.WriteResult) {
	if len(r.Unblocked) > 0 {
		fmt.Fprintf(w, "unblocked: %s\n", strings.Join(r.Unblocked, ", "))
	}
}

func createdText(w io.Writer, r *engine.WriteResult) {
	fmt.Fprintf(w, "created %s\n", r.ID)
	unblockedText(w, r)
}

// editText names the fields the server says changed, never their values.
func editText(w io.Writer, r *engine.WriteResult) {
	if names := changedNames(r.Changed); len(names) > 0 {
		fmt.Fprintf(w, "%s updated: %s (v%d)\n", r.ID, strings.Join(names, ", "), r.Version)
	} else {
		fmt.Fprintf(w, "%s unchanged (v%d)\n", r.ID, r.Version)
	}
	unblockedText(w, r)
}

func transitionText(w io.Writer, r *engine.WriteResult) {
	if s, ok := r.Changed["status"].(string); ok {
		fmt.Fprintf(w, "%s → %s (v%d)\n", r.ID, s, r.Version)
	} else {
		fmt.Fprintf(w, "%s unchanged (v%d)\n", r.ID, r.Version)
	}
	if l := r.Lease; l != nil {
		fmt.Fprintf(w, "held by %s in %s until %s\n", l.Holder, l.Status, l.ExpiresAt.Local().Format(clock))
	}
	unblockedText(w, r)
}

func releasedText(w io.Writer, r *engine.WriteResult) {
	fmt.Fprintf(w, "released %s\n", r.ID)
	unblockedText(w, r)
}

// changedNames lists a changed map's keys in changedFields' order, the
// bookkeeping ones left out.
func changedNames(ch map[string]any) []string {
	var names, rest []string
	for _, k := range fieldOrder {
		if _, ok := ch[k]; ok {
			names = append(names, k)
		}
	}
	for k := range ch {
		if !slices.Contains(fieldOrder, k) && !bookkeeping[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	return append(names, rest...)
}

func heartbeatText(w io.Writer, r *engine.LeaseResult) {
	fmt.Fprintf(w, "renewed %s for %s until %s\n", r.ID, r.Holder, r.ExpiresAt.Local().Format(clock))
}

func commentedText(w io.Writer, r *engine.CommentResult) {
	fmt.Fprintf(w, "commented on %s (comment %d)\n", r.ID, r.Comment)
}

func deletedText(w io.Writer, r *engine.DeleteResult) {
	switch {
	case !r.Deleted:
		fmt.Fprintf(w, "%s not deleted\n", r.ID)
	case r.Comment != 0:
		fmt.Fprintf(w, "deleted comment %d on %s\n", r.Comment, r.ID)
	case r.Attachment != 0:
		fmt.Fprintf(w, "removed attachment %d from %s\n", r.Attachment, r.ID)
	default:
		fmt.Fprintf(w, "deleted %s\n", r.ID)
	}
}

// batchText prints one line per op, as the single command would, then the
// refs. ops are the op kinds of the request, in order.
func batchText(ops []string) show {
	return func(raw json.RawMessage) error {
		var r struct {
			Refs    map[string]string `json:"refs"`
			Results []json.RawMessage `json:"results"`
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			return err
		}
		for i, res := range r.Results {
			op := ""
			if i < len(ops) {
				op = ops[i]
			}
			var f show
			switch op {
			case "create":
				f = as(createdText)
			case "update":
				f = as(editText)
			case "comment":
				f = as(commentedText)
			case "advance", "complete":
				f = as(transitionText)
			case "release":
				f = as(releasedText)
			default:
				f = func(raw json.RawMessage) error { _, err := fmt.Printf("%s %s\n", op, raw); return err }
			}
			if err := f(res); err != nil {
				return err
			}
		}
		if len(r.Refs) > 0 {
			refs := make([]string, 0, len(r.Refs))
			for k, v := range r.Refs {
				refs = append(refs, k+"="+v)
			}
			sort.Strings(refs)
			fmt.Printf("refs: %s\n", strings.Join(refs, " "))
		}
		return nil
	}
}

func projectsText(w io.Writer, r *struct {
	Projects []engine.ProjectView `json:"projects"`
}) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	for _, p := range r.Projects {
		fmt.Fprintf(tw, "%s\t%s\n", p.Prefix, p.Name)
	}
	tw.Flush()
}

func peopleText(w io.Writer, r *struct {
	People []api.Person `json:"people"`
}) {
	// Every row has the same cells, so tabwriter aligns them as one block;
	// trailing padding (rows without an email or flag) is trimmed after.
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 4, 2, ' ', tabwriter.DiscardEmptyColumns)
	for _, p := range r.People {
		flag := ""
		if p.Former {
			flag = "(former)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", p.Principal, p.Email, flag)
	}
	tw.Flush()
	for line := range strings.Lines(b.String()) {
		fmt.Fprintln(w, strings.TrimRight(line, " \n"))
	}
	if len(r.People) == 0 {
		fmt.Fprintln(w, "no members")
	}
}

func memberRemovedText(w io.Writer, p, to string, r *engine.RemoveResult) {
	if !r.Removed {
		fmt.Fprintf(w, "%s is not a member\n", p)
		return
	}
	fmt.Fprintf(w, "removed %s", p)
	if len(r.Unassigned) > 0 {
		fmt.Fprintf(w, "; unassigned %s", strings.Join(r.Unassigned, " "))
	}
	if len(r.Transferred) > 0 {
		fmt.Fprintf(w, "; reassigned %s to %s", strings.Join(r.Transferred, " "), to)
	}
	if len(r.Released) > 0 {
		fmt.Fprintf(w, "; released %s", strings.Join(r.Released, " "))
	}
	fmt.Fprintln(w)
}

func projectCreatedText(w io.Writer, p *engine.ProjectView) {
	fmt.Fprintf(w, "created project %s (%s)\n", p.Prefix, p.Name)
}

func statusesText(w io.Writer, r *struct {
	Statuses []model.Status `json:"statuses"`
}) {
	boardOrder(r.Statuses)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	for _, s := range r.Statuses {
		if s.SatisfiesDeps {
			fmt.Fprintf(tw, "%s\t%s\tsatisfies deps\n", s.Name, s.Category)
		} else {
			fmt.Fprintf(tw, "%s\t%s\n", s.Name, s.Category)
		}
	}
	tw.Flush()
}

// boardOrder sorts statuses as the board shows them: by category, then by
// position within it.
func boardOrder(ss []model.Status) {
	sort.SliceStable(ss, func(i, j int) bool {
		if ss[i].Category != ss[j].Category {
			return ss[i].Category < ss[j].Category
		}
		return ss[i].Position < ss[j].Position
	})
}

func labelsText(w io.Writer, r *struct {
	Labels []engine.LabelInfo `json:"labels"`
}) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	for _, l := range r.Labels {
		fmt.Fprintf(tw, "%s\t%d\n", l.Name, l.Count)
	}
	tw.Flush()
	if len(r.Labels) == 0 {
		fmt.Fprintln(w, "no labels")
	}
}

func vocabText(w io.Writer, v *api.Vocabulary) {
	ps := make([]string, len(v.Projects))
	for i, p := range v.Projects {
		ps[i] = fmt.Sprintf("%s (%s)", p.Prefix, p.Name)
	}
	boardOrder(v.Statuses)
	ss := make([]string, len(v.Statuses))
	for i, s := range v.Statuses {
		ss[i] = fmt.Sprintf("%s(%s)", s.Name, s.Category)
	}
	ls := make([]string, len(v.Labels))
	for i, l := range v.Labels {
		ls[i] = fmt.Sprintf("%s (%d)", l.Name, l.Count)
	}
	strict := "off"
	if v.Settings.StrictLabels {
		strict = "on"
	}
	fmt.Fprintf(w, "projects: %s\n", strings.Join(ps, ", "))
	fmt.Fprintf(w, "statuses: %s\n", strings.Join(ss, ", "))
	fmt.Fprintf(w, "ready status: %s\n", v.Settings.ReadyStatus)
	fmt.Fprintf(w, "strict labels: %s\n", strict)
	if len(v.Members) > 0 {
		fmt.Fprintf(w, "members: %s\n", strings.Join(v.Members, ", "))
	}
	if len(ls) > 0 {
		fmt.Fprintf(w, "labels: %s\n", strings.Join(ls, ", "))
	}
}

func statsText(w io.Writer, s *engine.Stats) {
	counts := func(m map[string]uint64) string {
		ks := make([]string, 0, len(m))
		for k := range m {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		for i, k := range ks {
			ks[i] = k + " " + strconv.FormatUint(m[k], 10)
		}
		return strings.Join(ks, ", ")
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "total\t%d\n", s.Total)
	fmt.Fprintf(tw, "open\t%d\n", s.Open)
	fmt.Fprintf(tw, "ready\t%d\n", s.Ready)
	fmt.Fprintf(tw, "blocked\t%d\n", s.Blocked)
	fmt.Fprintf(tw, "leased\t%d\n", s.Leased)
	if len(s.ByStatus) > 0 {
		fmt.Fprintf(tw, "by status\t%s\n", counts(s.ByStatus))
	}
	if len(s.ByCategory) > 0 {
		fmt.Fprintf(tw, "by category\t%s\n", counts(s.ByCategory))
	}
	fmt.Fprintf(tw, "cursor\t%d\n", s.Seq)
	tw.Flush()
}
