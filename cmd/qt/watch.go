package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/cutie-hq/cutie/internal/client"
)

func watchCmd() *cobra.Command {
	var since, project, until string
	var types, ids, notActors, labels []string
	var once, all, hold bool
	var timeout time.Duration
	cmd := &cobra.Command{Use: "watch", Short: "Stream changes (SSE); reconnects on drop", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		c, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		if timeout > 0 {
			var cancelT context.CancelFunc
			c, cancelT = context.WithTimeout(c, timeout)
			defer cancelT()
		}
		if hold && len(ids) == 0 {
			return errors.New("--hold needs --ids: the tickets whose leases you hold")
		}
		held := ids // --until may add a ticket to watch, not to hold
		cl := server()
		var u *untilCond
		if until != "" {
			var err error
			if u, err = parseUntil(c, cl, until); err != nil {
				return err
			}
			if !containsFold(ids, u.id) {
				ids = append(ids, u.id)
			}
		}
		// The default project applies unless the watch names tickets or a
		// project itself.
		if project == "" && !all && len(ids) == 0 {
			project = tgt.project
		}
		q := url.Values{}
		if len(types) > 0 {
			q.Set("types", strings.Join(types, ","))
		}
		if len(ids) > 0 {
			q.Set("ids", strings.Join(ids, ","))
		}
		if project != "" {
			q.Set("project", project)
		}
		if len(notActors) > 0 {
			q.Set("exclude_actors", strings.Join(notActors, ","))
		}
		// --until and --label read state before streaming: start the stream
		// from the cursor taken before that read, so nothing in between is
		// missed.
		if since == "" && (u != nil || len(labels) > 0) {
			ch, err := cl.Changes(c, nil, 0, 0)
			if err != nil {
				return err
			}
			since = strconv.FormatUint(ch.Cursor, 10)
		}
		if since != "" {
			q.Set("since", since)
		}
		var lf *labelFilter
		if len(labels) > 0 {
			var err error
			if lf, err = newLabelFilter(c, cl, labels); err != nil {
				return err
			}
		}
		out := cmd.OutOrStdout()
		// --hold renews now, so a lease you don't hold fails before the
		// stream starts, then keeps renewing until the watch ends.
		var h *holder
		if hold {
			h = &holder{cl: cl, ids: held}
			if err := h.start(c); err != nil {
				return h.lost(cmd, err, since)
			}
			var stop context.CancelFunc
			c, stop = context.WithCancel(c)
			defer stop()
			go h.run(c, stop)
		}
		show := func(e client.Event) {
			if asJSON {
				b, _ := json.Marshal(e)
				fmt.Fprintln(out, string(b))
			} else {
				fmt.Fprintln(out, eventLine(e, clock))
			}
		}
		if u != nil {
			done, err := u.now(c, cl)
			if err != nil {
				return err
			}
			if done != "" {
				fmt.Fprintf(out, "%s %s\n", u.id, done)
				fmt.Fprintf(cmd.ErrOrStderr(), "(next: --since %s)\n", since)
				return nil
			}
		}
		cur, known, err := cl.Follow(c, q, func(e client.Event) error {
			if h != nil && h.failed() != nil {
				return errHoldLost // don't print past the loss; resume before e
			}
			if lf != nil && !lf.keep(e) {
				return nil
			}
			show(e)
			if u != nil {
				done, err := u.event(e)
				if err != nil {
					return err
				}
				if done {
					return errWatchOnce
				}
				return nil
			}
			if once {
				return errWatchOnce
			}
			return nil
		})
		if client.Code(err) == "cursor_reset" {
			return fmt.Errorf("%w: re-read the tickets you follow, then watch again without --since", err)
		}
		stopped := errors.Is(err, errWatchOnce)
		if h != nil && !stopped {
			if lerr := h.failed(); lerr != nil {
				next := since
				if errors.Is(err, errHoldLost) {
					cur-- // Follow's cursor is the unshown event's seq
				}
				if known {
					next = strconv.FormatUint(cur, 10)
				}
				return h.lost(cmd, lerr, next)
			}
		}
		if err != nil && !stopped {
			return err
		}
		if !once && timeout == 0 && u == nil {
			return nil
		}
		if !known {
			return errors.New("timed out before the server answered")
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "(next: --since %d)\n", cur)
		if u != nil && !stopped {
			return fmt.Errorf("%s is not %s yet", u.id, u.want())
		}
		return nil
	}}
	f := cmd.Flags()
	f.StringVar(&since, "since", "", "resume after this cursor")
	f.StringSliceVar(&types, "types", nil, "event types or prefixes (ticket, lease, comment.added...); comment.outcome: outcome comments, from anyone (--exclude-actor never drops them)")
	f.StringSliceVar(&ids, "ids", nil, "only these tickets")
	f.StringVar(&project, "project", "", "only this project's tickets (its prefix; default: the repo's or login's project, unless --ids)")
	f.BoolVar(&all, "all-projects", false, "every project, not just the default one")
	f.StringSliceVarP(&labels, "label", "l", nil, "only tickets with these labels (all must match; key:* and prefix* allowed)")
	f.StringSliceVar(&notActors, "exclude-actor", nil, "drop events by this principal (repeatable; me = you)")
	f.BoolVar(&once, "once", false, "exit after the first matching event, printing the cursor to resume from")
	f.DurationVar(&timeout, "timeout", 0, "exit after this long (e.g. 14m), printing the cursor to resume from")
	f.BoolVar(&hold, "hold", false, "keep renewing the leases you hold on --ids while watching (never claims); exit 3 if one is lost")
	f.StringVar(&until, "until", "", "exit 0 when a ticket reaches a status: ID[:STATUS] (default: done or cancelled); with --timeout, exit 1 if it doesn't")
	return cmd
}

// --- --hold --------------------------------------------------------------

// holder renews the caller's leases on ids for as long as a watch runs: each
// at half its own length, renewed by that length, as heartbeat does. It only
// renews: before each heartbeat it checks the lease is the caller's, since an
// admin's heartbeat would also renew someone else's.
type holder struct {
	cl   *client.Client
	ids  []string
	me   string
	next map[string]time.Time // id → when to renew it

	mu  sync.Mutex
	err error // the first lease lost
}

// leaseLostError names the ticket whose lease could not be renewed.
type leaseLostError struct {
	id, why string
}

func (e *leaseLostError) Error() string { return e.id + " lease lost: " + e.why }

// start learns who the caller is and renews every lease once.
func (h *holder) start(ctx context.Context) error {
	var me struct {
		Principal string `json:"principal"`
	}
	if err := h.cl.Do(ctx, "GET", "/v1/me", nil, &me); err != nil {
		return err
	}
	h.me = me.Principal
	h.next = map[string]time.Time{}
	for _, id := range h.ids {
		if err := h.renew(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// renew checks id's lease is the caller's, renews it and schedules the next
// renewal at half the lease's length. The length is measured from the
// response, as expires_at - now: the ticket read carries no renewed_at. A
// refusal is a lost lease; a network error or a 5xx is returned as is, to
// retry.
func (h *holder) renew(ctx context.Context, id string) error {
	t, err := h.cl.Get(ctx, url.PathEscape(id), "lease")
	switch {
	case err != nil:
		return refused(id, err)
	case t.Lease == nil:
		return &leaseLostError{id, "no active lease"}
	case t.Lease.Holder != h.me:
		return &leaseLostError{id, "leased by " + t.Lease.Holder}
	}
	var r struct {
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := h.cl.Do(ctx, "POST", "/v1/tickets/"+url.PathEscape(id)+"/heartbeat", nil, &r); err != nil {
		return refused(id, err)
	}
	h.next[id] = time.Now().Add(max(time.Until(r.ExpiresAt)/2, time.Second))
	return nil
}

// run renews each lease when it is due until ctx ends; on a loss it records
// it and calls stop, which ends the watch.
func (h *holder) run(ctx context.Context, stop context.CancelFunc) {
	for {
		var id string
		var due time.Time
		for _, i := range h.ids {
			if id == "" || h.next[i].Before(due) {
				id, due = i, h.next[i]
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(due)):
		}
		rctx, cancel := context.WithTimeout(ctx, holdTimeout)
		err := h.renew(rctx, id)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return // the watch ended mid-renewal; nothing was lost
			}
			var l *leaseLostError
			if !errors.As(err, &l) {
				// Unreachable for now: retry soon. If it outlasts the
				// lease, the next check finds it gone.
				h.next[id] = time.Now().Add(holdRetry)
				continue
			}
			h.mu.Lock()
			h.err = err
			h.mu.Unlock()
			stop()
			return
		}
	}
}

// holdRetry is how soon a renewal that couldn't reach the server is retried.
var holdRetry = 5 * time.Second

// holdTimeout bounds one renewal. A request on a connection the network has
// silently dropped otherwise waits until the OS gives up on it (about 15
// minutes on Linux), and every lease waits behind it.
var holdTimeout = 10 * time.Second

// refused makes a server's refusal of id's renewal a lost lease; transport
// errors and 5xx pass through.
func refused(id string, err error) error {
	if e, ok := err.(*client.Error); ok && e.Status < 500 {
		return &leaseLostError{id, e.API.Message}
	}
	return err
}

func (h *holder) failed() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.err
}

// lost prints why the hold ended and the cursor to resume from, and exits
// 3. Other errors (qt can't reach the server at the start) stay errors.
func (h *holder) lost(cmd *cobra.Command, err error, next string) error {
	var l *leaseLostError
	if !errors.As(err, &l) {
		return err
	}
	fmt.Fprintln(cmd.OutOrStdout(), l.Error())
	if next != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "(next: --since %s)\n", next)
	}
	cmd.SilenceErrors = true
	return exitError{code: exitLeaseLost}
}

// errHoldLost stops the stream at the first event after a lost lease.
var errHoldLost = errors.New("lease lost")

// exitLeaseLost is qt watch --hold's exit code when a lease could not be
// renewed: distinct from 1 (any other failure) so a script can tell them apart.
const exitLeaseLost = 3

// errWatchOnce stops qt watch after the event it waited for.
var errWatchOnce = errors.New("once")

// eventLine is one event as qt watch and qt history print it: "<time> T-12
// alice <what happened>" (layout formats the time), e.g. "commented: <body on one line, cut at 200 runes>",
// "created "Title" (todo, p1)", "updated status=done assignee=bob". Events
// that aren't about one ticket (projects, statuses, settings) print their
// type and data. --json prints the raw event.
func eventLine(e client.Event, layout string) string {
	head := e.TS.Local().Format(layout) + " "
	if e.ID != "" {
		head += e.ID + " "
	}
	head += e.Actor + " "
	var d map[string]any
	_ = json.Unmarshal(e.Data, &d)
	str := func(k string) string { s, _ := d[k].(string); return s }
	until := func() string {
		if t, err := time.Parse(time.RFC3339Nano, str("expires_at")); err == nil {
			return " until " + t.Local().Format(clock)
		}
		return ""
	}
	of := func() string {
		if h := str("holder"); h != "" && h != e.Actor {
			return " of " + h
		}
		return ""
	}
	switch e.Type {
	case "comment.added":
		if o := str("outcome"); o != "" {
			return head + "outcome " + o + ": " + oneLine(str("body"), 200)
		}
		return head + "commented: " + oneLine(str("body"), 200)
	case "comment.deleted":
		return head + "deleted comment " + fmt.Sprint(d["comment"])
	case "ticket.created":
		s := head + "created " + strconv.Quote(oneLine(str("title"), 120))
		var meta []string
		if v := str("status"); v != "" {
			meta = append(meta, v)
		}
		if v, ok := d["priority"].(float64); ok {
			meta = append(meta, fmt.Sprintf("p%d", int(v)))
		}
		if len(meta) > 0 {
			s += " (" + strings.Join(meta, ", ") + ")"
		}
		return s
	case "ticket.updated":
		return head + "updated " + changedFields(d)
	case "ticket.deleted":
		return head + "deleted"
	case "lease.acquired":
		return head + "leased " + str("status") + until()
	case "lease.renewed":
		return head + "renewed the lease" + of() + until()
	case "lease.released":
		s := head + "released the lease" + of()
		if r := str("reason"); r != "" && r != "released" {
			s += " (" + strings.ReplaceAll(r, "_", " ") + ")"
		}
		return s
	case "lease.expired":
		return head + "lease" + of() + " expired"
	}
	return head + e.Type + " " + string(e.Data)
}

// changedFields renders a ticket.updated payload as "status=done
// assignee=bob labels=a,b body", in a fixed order; bookkeeping fields
// (version, status_id) are left out and a long body is just named.
func changedFields(d map[string]any) string {
	seen := map[string]bool{}
	for k := range bookkeeping {
		seen[k] = true
	}
	var parts []string
	add := func(k string, v any) {
		seen[k] = true
		switch x := v.(type) {
		case string:
			switch {
			case k == "body":
				parts = append(parts, "body")
			case x == "":
				parts = append(parts, k+"=-")
			case k == "title":
				parts = append(parts, k+"="+strconv.Quote(oneLine(x, 80)))
			default:
				parts = append(parts, k+"="+x)
			}
		case float64:
			parts = append(parts, fmt.Sprintf("%s=%d", k, int(x)))
		case []any:
			s := make([]string, 0, len(x))
			for _, el := range x {
				if str, ok := el.(string); ok {
					s = append(s, str)
				} else {
					b, _ := json.Marshal(el)
					s = append(s, string(b))
				}
			}
			if len(s) == 0 {
				parts = append(parts, k+"=-")
			} else {
				parts = append(parts, k+"="+strings.Join(s, ","))
			}
		default:
			parts = append(parts, k)
		}
	}
	for _, k := range fieldOrder {
		if v, ok := d[k]; ok {
			add(k, v)
		}
	}
	var rest []string
	for k := range d {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	for _, k := range rest {
		add(k, d[k])
	}
	return strings.Join(parts, " ")
}

// fieldOrder is the order changed ticket fields are named in; bookkeeping
// fields are never named.
var (
	fieldOrder  = []string{"title", "status", "priority", "assignee", "labels", "parent", "depends_on", "links", "meta", "body"}
	bookkeeping = map[string]bool{"version": true, "status_id": true}
)

// oneLine collapses whitespace and cuts s at max runes.
func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		s = string(r[:max]) + "…"
	}
	return s
}

func containsFold(list []string, s string) bool {
	for _, v := range list {
		if strings.EqualFold(v, s) {
			return true
		}
	}
	return false
}

// --- --until ---------------------------------------------------------------

// untilCond is --until ID[:STATUS]: the ticket reaching STATUS, or with no
// status any status in the done or cancelled category.
type untilCond struct {
	id       string
	status   string            // "" = finished
	category map[string]string // status name → category
}

func (u *untilCond) want() string {
	if u.status != "" {
		return u.status
	}
	return "done or cancelled"
}

func parseUntil(ctx context.Context, c *client.Client, v string) (*untilCond, error) {
	id, status, _ := strings.Cut(v, ":")
	if id == "" {
		return nil, fmt.Errorf("--until %q: want ID or ID:STATUS", v)
	}
	var st struct {
		Statuses []struct {
			Name     string `json:"name"`
			Category string `json:"category"`
		} `json:"statuses"`
	}
	if err := c.Do(ctx, "GET", "/v1/statuses", nil, &st); err != nil {
		return nil, err
	}
	u := &untilCond{id: id, category: map[string]string{}}
	var names []string
	for _, s := range st.Statuses {
		u.category[s.Name] = s.Category
		names = append(names, s.Name)
		if strings.EqualFold(s.Name, status) {
			u.status = s.Name
		}
	}
	if status != "" && u.status == "" {
		return nil, fmt.Errorf("--until %s: no status %q (statuses: %s)", v, status, strings.Join(names, ", "))
	}
	return u, nil
}

// reached reports whether a ticket in status is where --until waits for.
func (u *untilCond) reached(status string) bool {
	if u.status != "" {
		return status == u.status
	}
	c := u.category[status]
	return c == "done" || c == "cancelled"
}

// now checks the ticket's current status (and canonicalises its id); it
// returns the status when it is already there.
func (u *untilCond) now(ctx context.Context, c *client.Client) (string, error) {
	t, err := c.Get(ctx, url.PathEscape(u.id), "")
	if err != nil {
		return "", err
	}
	if t.ID != "" {
		u.id = t.ID
	}
	if u.reached(t.Status) {
		return t.Status, nil
	}
	return "", nil
}

// event reports whether e brings the ticket to the status.
func (u *untilCond) event(e client.Event) (bool, error) {
	if !strings.EqualFold(e.ID, u.id) {
		return false, nil
	}
	if e.Type == "ticket.deleted" {
		return true, fmt.Errorf("%s was deleted", u.id)
	}
	var d struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(e.Data, &d) == nil && d.Status != "" {
		return u.reached(d.Status), nil
	}
	return false, nil
}

// --- --label -------------------------------------------------------------

// labelFilter keeps the events of tickets whose labels match every pattern.
// The server's change feed has no label filter, so qt keeps the matching
// set itself: read once, then updated from each event's labels.
type labelFilter struct {
	patterns []string
	member   map[string]bool
}

func newLabelFilter(ctx context.Context, c *client.Client, patterns []string) (*labelFilter, error) {
	lf := &labelFilter{patterns: patterns, member: map[string]bool{}}
	v := url.Values{"limit": {"500"}, "category": {"todo", "active", "done", "cancelled"}}
	for _, p := range patterns {
		v.Add("label", p)
	}
	for {
		page, err := c.Query(ctx, v)
		if err != nil {
			return nil, err
		}
		for _, t := range page.Items {
			lf.member[t.ID] = true
		}
		if page.NextCursor == "" {
			return lf, nil
		}
		v.Set("cursor", page.NextCursor)
	}
}

func (lf *labelFilter) matches(labels []string) bool {
	for _, p := range lf.patterns {
		hit := false
		for _, l := range labels {
			if pre, ok := strings.CutSuffix(p, "*"); ok {
				hit = strings.HasPrefix(strings.ToLower(l), strings.ToLower(pre))
			} else {
				hit = strings.EqualFold(l, p)
			}
			if hit {
				break
			}
		}
		if !hit {
			return false
		}
	}
	return true
}

// keep reports whether to show e, keeping the set current: an event that
// takes a ticket into or out of the set is shown.
func (lf *labelFilter) keep(e client.Event) bool {
	if e.ID == "" {
		return false
	}
	before := lf.member[e.ID]
	after := before
	switch e.Type {
	case "ticket.created", "ticket.updated":
		var d struct {
			Labels *[]string `json:"labels"`
		}
		if json.Unmarshal(e.Data, &d) == nil && (d.Labels != nil || e.Type == "ticket.created") {
			var ls []string
			if d.Labels != nil {
				ls = *d.Labels
			}
			after = lf.matches(ls)
		}
	case "ticket.deleted":
		after = false
	}
	if after {
		lf.member[e.ID] = true
	} else {
		delete(lf.member, e.ID)
	}
	return before || after
}
