// Package mcp exposes cutie as an MCP server over streamable HTTP.
// Each session gets its own server bound to the authenticated principal,
// with tool descriptions rendered from the workspace's live vocabulary
// (statuses, known labels) to keep agents from inventing new ones.
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/extensions/skills"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/model"
)

// Version is reported to MCP clients.
var Version = "dev"

// ProjectHeader names a client's default project (a prefix). /mcp is
// stateless, so a client sends it on every request, e.g. `qt mcp` from the
// repo's mapped project; tools that take a project use it when the call
// leaves project out. It only fills in an argument the caller could pass itself.
const ProjectHeader = "X-Cutie-Project"

// Handler returns the streamable-HTTP MCP handler. It must be mounted
// behind api.Server's auth (which puts the actor in the request context).
//
// It is stateless: protocol 2026-07-28, which hosts need to load the served
// skills, runs over streamable HTTP only in stateless mode. Every request is
// authenticated on its own and gets its own server, so there is no session
// to bind to a token.
func Handler(svc *api.Service, log *slog.Logger) http.Handler {
	servers := &serverCache{m: map[serverKey]*sdk.Server{}}
	return sdk.NewStreamableHTTPHandler(func(r *http.Request) *sdk.Server {
		a, ok := api.ActorFrom(r.Context())
		if !ok {
			return nil
		}
		return servers.get(r.Context(), svc, a, r.Header.Get(ProjectHeader), baseURL(r))
	}, &sdk.StreamableHTTPOptions{
		Logger:       log,
		Stateless:    true,
		JSONResponse: true,
	})
}

// schemas caches the tools' input schemas across the servers built.
var schemas = sdk.NewSchemaCache()

// capabilities declares tools, resources (the skills' files) and the Skills
// extension, with no listChanged: a server never changes once built, and a
// stateless one couldn't notify outside a request anyway.
func capabilities() *sdk.ServerCapabilities {
	c := &sdk.ServerCapabilities{Tools: &sdk.ToolCapabilities{}, Resources: &sdk.ResourceCapabilities{}}
	c.AddExtension(skills.ExtensionID, nil)
	return c
}

// serverCache keeps built servers for reuse by later requests. Building one
// registers every tool, which costs about 2 ms (the SDK re-marshals each
// tool's schema to check it); a stateless handler would pay that on every
// request. A server depends only on its key, so a cached one is the server
// the request would have built. A changed vocabulary is a new key; old
// entries are evicted at the cap.
type serverCache struct {
	mu sync.Mutex
	m  map[serverKey]*sdk.Server
}

type serverKey struct {
	actor                model.Actor
	project, base, vocab string
}

const maxServers = 256

func (c *serverCache) get(ctx context.Context, svc *api.Service, a model.Actor, project, base string) *sdk.Server {
	s := &srv{svc: svc, actor: a, base: base}
	v, err := svc.Vocabulary(ctx, a)
	if err != nil {
		return newServer(s, "") // not cached: a failed read must not stick
	}
	vocab := describe(v, s.defaultProject(v, strings.TrimSpace(project)))
	k := serverKey{actor: a, project: s.project, base: base, vocab: vocab}
	c.mu.Lock()
	server, ok := c.m[k]
	c.mu.Unlock()
	if ok {
		return server
	}
	server = newServer(s, vocab)
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) >= maxServers {
		for old := range c.m {
			delete(c.m, old)
			break
		}
	}
	c.m[k] = server
	return server
}

// baseURL is the scheme and host the client reached this server on, for
// the signed attachment URLs the session hands out: by construction a URL
// the agent can reach. X-Forwarded-Proto is trusted as the session cookie's
// Secure flag trusts it; proxies must preserve Host.
func baseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

const instructions = `cutie: an agent-native ticketing system.

Workflow for doing work:
1. claim_next — atomically leases the most urgent ready ticket (deps done, not leased). Returns the full spec (body). To take specific tickets, claim(ids) leases all of them or none.
2. Work. For long tasks, claim with a ttl_seconds that fits and call heartbeat before the lease expires; it renews by that length.
3. complete, or advance to hand off to the next stage (to: "in_review" names it). Claiming never moves a ticket; your lease shows you're on it, and you advance explicitly when the stage is done. The response lists tickets you just unblocked.

Planning: use batch to create an epic, its children and their depends_on edges atomically with $refs.
Dependencies drive scheduling: a ticket is only claimable once everything it depends_on is done.
"Blocked" is derived, never a status. Tickets with open children are containers and are not claimable.
Responses are terse; absent fields are empty or false. Ask for more with fields (e.g. "+body" or "all"); only get_ticket returns comments.
Agent skills for working this board are served by this server (skill, commander, review-loop, review, qa, mr-review, pair); start with skill://skill/SKILL.md. The setup skill tailors them to a repo (CUTIE.md) and installs the scripts commander runs.`

type srv struct {
	svc   *api.Service
	actor model.Actor
	// project is the session's default project (canonical prefix), from
	// ProjectHeader; "" for none.
	project string
	// base is the scheme and host for signed URLs (baseURL).
	base string
}

// proj is the project a call means: its own, else the session default;
// "*" is every project.
func (s *srv) proj(p string) string {
	switch p {
	case "":
		return s.project
	case "*":
		return ""
	}
	return p
}

// newServer builds the MCP server for s, with vocab (describe) rendered
// into its instructions and tool descriptions.
func newServer(s *srv, vocab string) *sdk.Server {
	a := s.actor
	server := sdk.NewServer(&sdk.Implementation{Name: "cutie", Version: Version},
		&sdk.ServerOptions{Instructions: instructions + vocab, SchemaCache: schemas, Capabilities: capabilities()})

	ro := &sdk.ToolAnnotations{ReadOnlyHint: true}
	add(server, &sdk.Tool{Name: "claim_next", Description: "Atomically claim (lease) the most urgent, oldest claimable ticket. " +
		"Default status is the workspace ready status. Returns {ticket:null} when nothing is claimable. " +
		"To take specific tickets, use claim." + vocab}, s.claim)
	add(server, &sdk.Tool{Name: "claim", Description: "Lease every named ticket, all or none, in whatever status it is in (claiming never moves a ticket). " +
		"Returns {tickets:[...]} with full specs in the order named. If any can't be claimed (not found, finished, leased, blocked, has open children), " +
		"nothing is leased and why gives the reason for each that can't."}, s.claimIDs)
	add(server, &sdk.Tool{Name: "heartbeat", Description: "Extend your lease on a ticket by its own length (the ttl it was claimed with)."}, s.heartbeat)
	add(server, &sdk.Tool{Name: "release", Description: "Give up your lease without changing status."}, s.release)
	add(server, &sdk.Tool{Name: "complete", Description: "Mark a ticket done. Returns tickets that just became unblocked."}, s.complete)
	add(server, &sdk.Tool{Name: "advance", Description: "Hand a ticket to the next stage: the next status in order, or the one named in to (e.g. to: \"in_review\"). Releases your lease so that stage can claim it; hold: true keeps your lease in the new status instead (to move a ticket you go on working). Returns tickets that just became unblocked."}, s.advance)
	add(server, &sdk.Tool{Name: "get_ticket", Description: "Read one ticket. Default fields are a summary; \"all\" returns everything, comments included. Or add to the summary: \"+body\", \"+comments\", \"+attachments\", etc.", Annotations: ro}, s.get)
	add(server, &sdk.Tool{Name: "query_tickets", Description: "Filter tickets. All clauses are ANDed; label \"key:*\" matches any value." + vocab, Annotations: ro}, s.query)
	add(server, &sdk.Tool{Name: "create_ticket", Description: "Create one ticket. For several related tickets use batch." + vocab}, s.create)
	add(server, &sdk.Tool{Name: "update_ticket", Description: "Patch a ticket. Pass if_version to guard against concurrent edits (conflicts return the current version)."}, s.update)
	add(server, &sdk.Tool{Name: "batch", Description: batchDesc}, s.batch)
	add(server, &sdk.Tool{Name: "add_comment", Description: "Append a comment to a ticket."}, s.comment)
	add(server, &sdk.Tool{Name: "delete_comment", Description: "Permanently deletes one of your own comments (or, as admin, anyone's) and cannot be undone. " +
		"Prefer adding a comment that corrects it."}, s.deleteComment)
	add(server, &sdk.Tool{Name: "attach_file", Description: "Attach a file to a ticket (max 100 MiB). Returns a url: PUT the file's bytes to it, " +
		"e.g. curl -fsS -T <file> '<url>'. It needs no token, works once, for 10 minutes. " +
		"On a local board it returns a command to run instead (replace FILE)."}, s.attachFile)
	add(server, &sdk.Tool{Name: "get_attachment", Description: "Get a url to download one attachment (ids from get_ticket fields=+attachments), " +
		"e.g. curl -fsS '<url>' -o <file>. It needs no token and works for 10 minutes. On a local board it returns a command to run instead.", Annotations: ro}, s.getAttachment)
	add(server, &sdk.Tool{Name: "remove_attachment", Description: "Remove an attachment from a ticket."}, s.removeAttachment)
	add(server, &sdk.Tool{Name: "get_plan", Description: "Dependency plan under a ticket: open work grouped into parallel waves, plus the critical path.", Annotations: ro}, s.plan)
	add(server, &sdk.Tool{Name: "wait_for_changes", Description: "Block until events after cursor happen (or wait_seconds pass, max 60). Call without since to get the current cursor.", Annotations: ro}, s.changes)
	add(server, &sdk.Tool{Name: "ticket_history", Description: "Everything that happened to one ticket (edits, status changes, leases, comments), oldest first.", Annotations: ro}, s.history)
	add(server, &sdk.Tool{Name: "workspace_stats", Description: "Counts by status and category, plus ready, blocked and leased totals.", Annotations: ro}, s.stats)
	add(server, &sdk.Tool{Name: "describe_workspace", Description: "Projects (ticket id prefixes), statuses (with categories), known labels with counts, and settings.", Annotations: ro}, s.describe)
	add(server, &sdk.Tool{Name: "list_labels", Description: "Labels with counts. Patterns: name, key:*, or prefix*.", Annotations: ro}, s.labels)
	// delete_ticket is listed only to admin sessions: write-scope agents
	// never see it (or pay for its description). The HTTP API still answers
	// a write token with forbidden and a hint to cancel.
	if a.Can(model.ScopeAdmin) {
		add(server, &sdk.Tool{Name: "delete_ticket", Description: "Permanently deletes the ticket and cannot be undone. " +
			"Prefer update_ticket(status=cancelled) unless the ticket was created by mistake. " +
			"if_version is required. Refused while someone else holds the lease, while it has children, or while an open ticket depends on it."}, s.deleteTicket)
	}
	addSkills(server)
	return server
}

const batchDesc = `Apply several operations atomically (all or nothing). ops is an array of objects:
  {"op":"create","ref":"$a","title":"...", ...create fields...}
  {"op":"update","id":"AUTH-12" or "$a", ...update fields...}
  {"op":"comment","id":"...","body":"...","outcome":"passed"}   (outcome is optional: passed or failed marks your stage's result)
  {"op":"complete"|"release","id":"..."}
  {"op":"advance","id":"...","to":"in_review"}   (to is optional; default: the next status; "hold":true keeps your lease)
Refs ($name) defined by a create can be used as id, parent, depends_on or a link's id in later ops; never inside text (title, body, comment), which is stored as written.
To end a stage in one call: an outcome comment, then advance.`

// defaultProject sets the session's default project from the client's
// header and returns the line that tells the agent about it. A prefix the
// workspace doesn't have leaves no default (a stale client setting must not
// break the session) and says so.
func (s *srv) defaultProject(v *api.Vocabulary, want string) string {
	if want == "" {
		return ""
	}
	for _, p := range v.Projects {
		if strings.EqualFold(p.Prefix, want) {
			s.project = p.Prefix
			if len(v.Projects) == 1 {
				return "" // the only project is the default anyway
			}
			return "\nDefault project (set by this client): " + p.Prefix + ". create_ticket, batch creates, claim_next and query_tickets use it when you leave project out; project \"*\" means every project."
		}
	}
	return "\nThis client asked for default project " + want + ", which this workspace doesn't have: there is no default project."
}

func describe(v *api.Vocabulary, project string) string {
	var sts []string
	for _, s := range v.Statuses {
		sts = append(sts, s.Name+"("+s.Category.String()+")")
	}
	var labels []string
	for i, l := range v.Labels {
		if i >= 200 {
			labels = append(labels, "...")
			break
		}
		labels = append(labels, l.Name)
	}
	out := ""
	// One project needs no mention: ids carry its prefix and creates default
	// to it.
	switch len(v.Projects) {
	case 0:
		out += "\nNo projects yet: an admin must create one (a ticket id prefix) before tickets can be created."
	case 1:
	default:
		var ps []string
		for _, p := range v.Projects {
			ps = append(ps, p.Prefix+" ("+p.Name+")")
		}
		out += "\nProjects (ticket id prefixes): " + strings.Join(ps, ", ") + "."
		if !strings.HasPrefix(project, "\nDefault project") {
			out += " Name one when creating a ticket."
		}
	}
	out += project
	out += "\nStatuses in order: " + strings.Join(sts, ", ") + ". Ready status: " + v.Settings.ReadyStatus + "."
	if len(labels) > 0 {
		out += "\nKnown labels (reuse these): " + strings.Join(labels, ", ") + "."
	}
	if v.Settings.StrictLabels {
		out += " Strict labels: unknown labels are rejected."
	}
	return out
}

// add registers a tool whose handler returns any JSON-able value; output is
// compact JSON text (no duplicate structured content, to save tokens).
func add[In any](s *sdk.Server, t *sdk.Tool, h func(ctx context.Context, in In) (any, error)) {
	sdk.AddTool(s, t, func(ctx context.Context, _ *sdk.CallToolRequest, in In) (_ *sdk.CallToolResult, _ any, err error) {
		// The SDK runs handlers without recover; a bug must fail one call,
		// not the whole multi-tenant process.
		defer func() {
			if p := recover(); p != nil {
				slog.Error("mcp tool panic", "tool", t.Name, "panic", p, "stack", string(debug.Stack()))
				err = fmt.Errorf("internal error in %s", t.Name)
			}
		}()
		v, err := h(ctx, in)
		if err != nil {
			me := api.AsModelError(err)
			b, _ := json.Marshal(map[string]any{"error": me})
			return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: string(b)}}}, nil, nil
		}
		var b []byte
		if raw, ok := v.(json.RawMessage); ok {
			b = raw
		} else if b, err = json.Marshal(v); err != nil {
			return nil, nil, err
		}
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: string(b)}}}, nil, nil
	})
}

func (s *srv) write(ctx context.Context, idem string, need model.Scope, fn func(tx *engine.Tx) (any, error)) (any, error) {
	res, err := s.svc.Write(ctx, s.actor, need, idem, fn)
	if err != nil {
		return nil, err
	}
	b, err := api.ResultJSON(res)
	return json.RawMessage(b), err
}

// byID runs a write on the ticket id names, resolved inside the command so
// the lookup and the write see the same state.
func byID(id string, fn func(tx *engine.Tx, n uint32) (any, error)) func(tx *engine.Tx) (any, error) {
	return func(tx *engine.Tx) (any, error) {
		n, err := tx.Resolve(id)
		if err != nil {
			return nil, err
		}
		return fn(tx, n)
	}
}

// --- tool inputs ----------------------------------------------------------

type claimIn struct {
	Project    string   `json:"project,omitempty" jsonschema:"only this project's tickets (its prefix, e.g. AUTH); default: the session's default project, else the whole workspace; * for every project"`
	Status     string   `json:"status,omitempty" jsonschema:"stage queue to claim from (default: the ready status)"`
	Labels     []string `json:"labels,omitempty" jsonschema:"all must match; key:* matches any value"`
	Assignee   string   `json:"assignee,omitempty" jsonschema:"comma list of me, - (unassigned) and principal names; any matches, e.g. me,-"`
	Parent     string   `json:"parent,omitempty" jsonschema:"only children of this ticket"`
	TTLSeconds int      `json:"ttl_seconds,omitempty" jsonschema:"lease length, 5-3600 (default 300); heartbeats renew by it"`
}

func (s *srv) claim(ctx context.Context, in claimIn) (any, error) {
	ci := engine.ClaimInput{Project: s.proj(in.Project), Status: in.Status, Labels: in.Labels, Assignee: in.Assignee, Parent: in.Parent,
		TTL: time.Duration(in.TTLSeconds) * time.Second}
	return s.write(ctx, "", model.ScopeWrite, func(tx *engine.Tx) (any, error) { return tx.Claim(&ci) })
}

type claimIDsIn struct {
	IDs        []string `json:"ids" jsonschema:"the tickets to lease, e.g. AUTH-12; all or none (at most 100)"`
	TTLSeconds int      `json:"ttl_seconds,omitempty" jsonschema:"lease length, 5-3600 (default 300); heartbeats renew by it"`
}

func (s *srv) claimIDs(ctx context.Context, in claimIDsIn) (any, error) {
	ci := engine.ClaimIDsInput{IDs: in.IDs, TTL: time.Duration(in.TTLSeconds) * time.Second}
	return s.write(ctx, "", model.ScopeWrite, func(tx *engine.Tx) (any, error) { return tx.ClaimIDs(&ci) })
}

type idIn struct {
	ID string `json:"id" jsonschema:"ticket id, e.g. AUTH-12"`
}

type heartbeatIn struct {
	ID string `json:"id" jsonschema:"ticket id"`
}

func (s *srv) heartbeat(ctx context.Context, in heartbeatIn) (any, error) {
	return s.write(ctx, "", model.ScopeWrite, byID(in.ID, func(tx *engine.Tx, n uint32) (any, error) {
		return tx.Heartbeat(n)
	}))
}

func (s *srv) release(ctx context.Context, in idIn) (any, error) {
	return s.write(ctx, "", model.ScopeWrite, byID(in.ID, func(tx *engine.Tx, n uint32) (any, error) { return tx.Release(n) }))
}

type transitionIn struct {
	ID        string  `json:"id" jsonschema:"ticket id"`
	IfVersion *uint64 `json:"if_version,omitempty" jsonschema:"fail if the ticket is not at this version"`
}

func (s *srv) complete(ctx context.Context, in transitionIn) (any, error) {
	return s.write(ctx, "", model.ScopeWrite, byID(in.ID, func(tx *engine.Tx, n uint32) (any, error) { return tx.Complete(n, in.IfVersion) }))
}

type advanceIn struct {
	ID        string  `json:"id" jsonschema:"ticket id"`
	To        string  `json:"to,omitempty" jsonschema:"target status, e.g. in_review (default: the next status in order)"`
	Hold      bool    `json:"hold,omitempty" jsonschema:"keep your lease in the new status instead of releasing it (you must hold it)"`
	IfVersion *uint64 `json:"if_version,omitempty" jsonschema:"fail if the ticket is not at this version"`
}

func (s *srv) advance(ctx context.Context, in advanceIn) (any, error) {
	return s.write(ctx, "", model.ScopeWrite, byID(in.ID, func(tx *engine.Tx, n uint32) (any, error) { return tx.Advance(n, in.To, in.IfVersion, in.Hold) }))
}

type getIn struct {
	ID     string `json:"id" jsonschema:"ticket id"`
	Fields string `json:"fields,omitempty" jsonschema:"comma list, \"+field\" to add to the summary, or \"all\" for every field; fields: body parent depends_on blocked_by unblocks children links meta lease reporter comments attachments"`
}

func (s *srv) get(ctx context.Context, in getIn) (any, error) {
	f, err := engine.ParseFields(in.Fields, engine.AllFields|engine.FComments)
	if err != nil {
		return nil, err
	}
	return s.svc.Get(ctx, s.actor, in.ID, f)
}

type queryIn struct {
	Project  string   `json:"project,omitempty" jsonschema:"only this project's tickets (its prefix, e.g. AUTH); default: the session's default project, else the whole workspace; * for every project"`
	Status   []string `json:"status,omitempty" jsonschema:"any of these statuses"`
	Category []string `json:"category,omitempty" jsonschema:"any of todo, active, done, cancelled"`
	Labels   []string `json:"labels,omitempty" jsonschema:"all must match; key:* matches any value"`
	Assignee string   `json:"assignee,omitempty" jsonschema:"comma list of me, - (unassigned) and principal names; any matches, e.g. me,-"`
	Reporter string   `json:"reporter,omitempty" jsonschema:"who created the ticket: principal name or me"`
	Parent   string   `json:"parent,omitempty" jsonschema:"direct children of this ticket"`
	Ready    *bool    `json:"ready,omitempty" jsonschema:"claimable now"`
	Blocked  *bool    `json:"blocked,omitempty" jsonschema:"has unfinished dependencies"`
	Text     string   `json:"text,omitempty" jsonschema:"full-text search over title, body and comments; words are stemmed, word* for prefix, no other operators; best match first. Hits contain every word. If fewer than 50 tickets do, the 10 best with only some of the words follow them, in relevance order only (match: any; every_word: how many come first with every word). If none do, you get those with any of them (match: any), best first. Over 10,000 every-word matches is too_broad"`
	Fields   string   `json:"fields,omitempty" jsonschema:"as in get_ticket, but never comments"`
	Order    string   `json:"order,omitempty" jsonschema:"relevance (best match first; the default with text), n (oldest first; the default otherwise), -n, or priority"`
	Cursor   string   `json:"cursor,omitempty"`
	Limit    int      `json:"limit,omitempty" jsonschema:"default 50, max 500"`
}

func (s *srv) query(ctx context.Context, in queryIn) (any, error) {
	f, err := engine.ParseFields(in.Fields, engine.AllFields)
	if err != nil {
		return nil, err
	}
	q := &api.QueryParams{Text: in.Text, Query: engine.Query{
		Project: s.proj(in.Project), Statuses: in.Status, Categories: in.Category, Labels: in.Labels, Assignee: in.Assignee,
		Reporter: in.Reporter, Parent: in.Parent, Ready: in.Ready, Blocked: in.Blocked, Fields: f &^ engine.FComments,
		Order: in.Order, Cursor: in.Cursor, Limit: in.Limit,
	}}
	return s.svc.Query(ctx, s.actor, q)
}

type linkIn struct {
	Type string `json:"type" jsonschema:"e.g. relates, duplicates; mr for a merge/pull request"`
	ID   string `json:"id,omitempty" jsonschema:"a ticket id; or set url instead"`
	URL  string `json:"url,omitempty" jsonschema:"an http(s) URL; or set id instead"`
}

func linkViews(in []linkIn) []engine.LinkView {
	var out []engine.LinkView
	for _, l := range in {
		out = append(out, engine.LinkView{Type: l.Type, Target: l.ID, URL: l.URL})
	}
	return out
}

type createIn struct {
	Project   string         `json:"project,omitempty" jsonschema:"project prefix, e.g. AUTH; default: the session's default project; required when the workspace has several projects and there is no default"`
	Title     string         `json:"title"`
	Body      string         `json:"body,omitempty" jsonschema:"the full task spec (markdown)"`
	Status    string         `json:"status,omitempty"`
	Assignee  string         `json:"assignee,omitempty" jsonschema:"me or a member's principal"`
	Priority  *int           `json:"priority,omitempty" jsonschema:"0 (most urgent) to 3; default 2"`
	Labels    []string       `json:"labels,omitempty" jsonschema:"key:value labels, e.g. area:auth"`
	Parent    string         `json:"parent,omitempty"`
	DependsOn []string       `json:"depends_on,omitempty" jsonschema:"tickets that must be done before this can start"`
	Links     []linkIn       `json:"links,omitempty"`
	Meta      map[string]any `json:"meta,omitempty"`
}

func (c *createIn) toEngine() (*engine.CreateInput, error) {
	ci := &engine.CreateInput{Project: c.Project, Title: c.Title, Body: c.Body, Status: c.Status, Assignee: c.Assignee,
		Priority: c.Priority, Labels: c.Labels, Parent: c.Parent, DependsOn: c.DependsOn}
	ci.Links = linkViews(c.Links)
	if c.Meta != nil {
		b, err := json.Marshal(c.Meta)
		if err != nil {
			return nil, model.Invalid("meta: %v", err)
		}
		ci.Meta = b
	}
	return ci, nil
}

func (s *srv) create(ctx context.Context, in createIn) (any, error) {
	in.Project = s.proj(in.Project)
	ci, err := in.toEngine()
	if err != nil {
		return nil, err
	}
	return s.write(ctx, "", model.ScopeWrite, func(tx *engine.Tx) (any, error) { return tx.Create(ci) })
}

type updateIn struct {
	ID           string         `json:"id"`
	IfVersion    *uint64        `json:"if_version,omitempty"`
	Title        *string        `json:"title,omitempty"`
	Body         *string        `json:"body,omitempty" jsonschema:"replaces the whole body"`
	Status       *string        `json:"status,omitempty"`
	Assignee     *string        `json:"assignee,omitempty" jsonschema:"me or a member's principal; empty string unassigns"`
	Priority     *int           `json:"priority,omitempty"`
	Labels       []string       `json:"labels,omitempty" jsonschema:"replace all labels"`
	AddLabels    []string       `json:"add_labels,omitempty"`
	RemoveLabels []string       `json:"remove_labels,omitempty"`
	Parent       *string        `json:"parent,omitempty" jsonschema:"empty string clears"`
	DependsOn    []string       `json:"depends_on,omitempty" jsonschema:"replace all dependencies"`
	AddDeps      []string       `json:"add_depends_on,omitempty"`
	RemoveDeps   []string       `json:"remove_depends_on,omitempty"`
	Links        []linkIn       `json:"links,omitempty" jsonschema:"replace all links"`
	AddLinks     []linkIn       `json:"add_links,omitempty" jsonschema:"e.g. [{type: mr, url: https://...}]; one already there is a no-op"`
	RemoveLinks  []linkIn       `json:"remove_links,omitempty"`
	Meta         map[string]any `json:"meta,omitempty" jsonschema:"replaces meta"`
}

func (s *srv) update(ctx context.Context, in updateIn) (any, error) {
	ui := &engine.UpdateInput{IfVersion: in.IfVersion, Title: in.Title, Body: in.Body, Status: in.Status,
		Assignee: in.Assignee, Priority: in.Priority, AddLabels: in.AddLabels, RemoveLabels: in.RemoveLabels,
		Parent: in.Parent, AddDeps: in.AddDeps, RemoveDeps: in.RemoveDeps,
		AddLinks: linkViews(in.AddLinks), RemoveLinks: linkViews(in.RemoveLinks)}
	if in.Links != nil {
		ls := linkViews(in.Links)
		ui.Links = &ls
	}
	if in.Labels != nil {
		ui.Labels = &in.Labels
	}
	if in.DependsOn != nil {
		ui.DependsOn = &in.DependsOn
	}
	if in.Meta != nil {
		var err error
		if ui.Meta, err = json.Marshal(in.Meta); err != nil {
			return nil, model.Invalid("meta: %v", err)
		}
	}
	return s.write(ctx, "", model.ScopeWrite, byID(in.ID, func(tx *engine.Tx, n uint32) (any, error) { return tx.Update(n, ui) }))
}

type batchIn struct {
	Ops []map[string]any `json:"ops" jsonschema:"operations, applied in order"`
}

func (s *srv) batch(ctx context.Context, in batchIn) (any, error) {
	raw, err := json.Marshal(in.Ops)
	if err != nil {
		return nil, err
	}
	var ops []engine.BatchOp
	if err := json.Unmarshal(raw, &ops); err != nil {
		return nil, model.Invalid("%v", err)
	}
	for _, op := range ops {
		if op.Create != nil {
			op.Create.Project = s.proj(op.Create.Project)
		}
	}
	return s.write(ctx, "", model.ScopeWrite, func(tx *engine.Tx) (any, error) { return tx.Batch(ops) })
}

type commentIn struct {
	ID      string `json:"id"`
	Body    string `json:"body"`
	Outcome string `json:"outcome,omitempty" jsonschema:"passed or failed: this comment is your stage's result. Omit otherwise"`
}

func (s *srv) comment(ctx context.Context, in commentIn) (any, error) {
	return s.write(ctx, "", model.ScopeWrite, byID(in.ID, func(tx *engine.Tx, n uint32) (any, error) { return tx.Comment(n, in.Body, in.Outcome) }))
}

type deleteTicketIn struct {
	ID        string `json:"id" jsonschema:"ticket id"`
	IfVersion uint64 `json:"if_version" jsonschema:"the version you read; the delete fails if the ticket changed since"`
}

func (s *srv) deleteTicket(ctx context.Context, in deleteTicketIn) (any, error) {
	return s.write(ctx, "", model.ScopeAdmin, byID(in.ID, func(tx *engine.Tx, n uint32) (any, error) { return tx.Delete(n, &in.IfVersion) }))
}

type deleteCommentIn struct {
	ID      string `json:"id" jsonschema:"ticket id"`
	Comment uint64 `json:"comment" jsonschema:"comment id, from get_ticket fields=+comments"`
}

func (s *srv) deleteComment(ctx context.Context, in deleteCommentIn) (any, error) {
	return s.write(ctx, "", model.ScopeWrite, byID(in.ID, func(tx *engine.Tx, n uint32) (any, error) { return tx.DeleteComment(n, in.Comment) }))
}

type attachFileIn struct {
	ID          string `json:"id" jsonschema:"ticket id"`
	Name        string `json:"name" jsonschema:"file name to store, e.g. screenshot.png"`
	ContentType string `json:"content_type,omitempty" jsonschema:"e.g. image/png; default: from the upload, else the name's extension"`
}

// localCommand is what an MCP client on a local board runs instead of
// using a URL: the board's daemon listens only on a Unix socket.
type localCommand struct {
	Command string `json:"command"`
}

func (s *srv) attachFile(ctx context.Context, in attachFileIn) (any, error) {
	if !s.svc.CanSign() {
		if err := engine.CheckAttachmentName(in.Name); err != nil {
			return nil, err
		}
		v, err := s.svc.Get(ctx, s.actor, in.ID, 0)
		if err != nil {
			return nil, err
		}
		cmd := fmt.Sprintf("qt attachment add %s FILE --name %s --as %s", v.ID, shellQuote(in.Name), s.actor.Name)
		if in.ContentType != "" {
			cmd += " --type " + shellQuote(in.ContentType)
		}
		return localCommand{cmd}, nil
	}
	return s.svc.UploadURL(ctx, s.actor, s.base, in.ID, in.Name, in.ContentType)
}

type attachmentIn struct {
	ID         string `json:"id" jsonschema:"ticket id"`
	Attachment uint64 `json:"attachment" jsonschema:"attachment id, from get_ticket fields=+attachments"`
}

func (s *srv) getAttachment(ctx context.Context, in attachmentIn) (any, error) {
	if !s.svc.CanSign() {
		v, err := s.svc.Get(ctx, s.actor, in.ID, engine.FAttachments)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(v.Attachments, func(a model.Attachment) bool { return a.ID == in.Attachment }) {
			return nil, model.NotFound("attachment %d not found on %s", in.Attachment, v.ID)
		}
		return localCommand{fmt.Sprintf("qt attachment get %s %d -o FILE", v.ID, in.Attachment)}, nil
	}
	return s.svc.DownloadURL(ctx, s.actor, s.base, in.ID, in.Attachment)
}

func (s *srv) removeAttachment(ctx context.Context, in attachmentIn) (any, error) {
	return s.write(ctx, "", model.ScopeWrite, byID(in.ID, func(tx *engine.Tx, n uint32) (any, error) { return tx.Detach(n, in.Attachment) }))
}

// shellQuote quotes s for a POSIX shell.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func (s *srv) plan(ctx context.Context, in idIn) (any, error) {
	return s.svc.Read(ctx, s.actor, func(st *engine.State) (any, error) {
		n, err := st.Resolve(in.ID)
		if err != nil {
			return nil, err
		}
		return st.Plan(n)
	})
}

type changesIn struct {
	Since         *uint64    `json:"since,omitempty" jsonschema:"cursor from a previous call"`
	SinceTS       *time.Time `json:"since_ts,omitempty" jsonschema:"cursor_ts from the previous call; lets the server detect a history reset (cursor_reset error: start again without since)"`
	WaitSeconds   int        `json:"wait_seconds,omitempty" jsonschema:"max 60; default 30"`
	Types         []string   `json:"types,omitempty" jsonschema:"event types or prefixes, e.g. ticket.updated, lease; comment.outcome: outcome comments, from anyone"`
	IDs           []string   `json:"ids,omitempty" jsonschema:"only these tickets"`
	Project       string     `json:"project,omitempty" jsonschema:"only this project's tickets (its prefix, e.g. AUTH); default: the whole workspace"`
	ExcludeActors []string   `json:"exclude_actors,omitempty" jsonschema:"drop events by these principals; me is you. Never drops comment.outcome matches (on purpose)"`
}

func (s *srv) changes(ctx context.Context, in changesIn) (any, error) {
	f, err := s.svc.WatchFilter(ctx, s.actor, map[string][]string{"types": in.Types, "ids": in.IDs, "project": {in.Project}, "exclude_actors": in.ExcludeActors})
	if err != nil {
		return nil, err
	}
	wait := time.Duration(in.WaitSeconds) * time.Second
	if in.WaitSeconds == 0 {
		wait = 30 * time.Second
	}
	var sinceTS time.Time
	if in.SinceTS != nil {
		sinceTS = *in.SinceTS
	}
	return s.svc.Changes(ctx, s.actor, in.Since, sinceTS, wait, f, 0)
}

type emptyIn struct{}

func (s *srv) describe(ctx context.Context, _ emptyIn) (any, error) {
	return s.svc.Vocabulary(ctx, s.actor)
}

type labelsIn struct {
	In    []string `json:"in,omitempty" jsonschema:"keep any match (default: all)"`
	NotIn []string `json:"not_in,omitempty" jsonschema:"drop any match; wins over in"`
}

type labelsOut struct {
	Labels []engine.LabelInfo `json:"labels"`
}

func (s *srv) labels(ctx context.Context, in labelsIn) (any, error) {
	ls, err := s.svc.Labels(ctx, s.actor, in.In, in.NotIn)
	if err != nil {
		return nil, err
	}
	return labelsOut{Labels: ls}, nil
}

type historyIn struct {
	ID    string `json:"id" jsonschema:"ticket id"`
	Since uint64 `json:"since,omitempty" jsonschema:"only events after this cursor (next_cursor from a previous call)"`
	Limit int    `json:"limit,omitempty" jsonschema:"default 200, max 1000"`
}

func (s *srv) history(ctx context.Context, in historyIn) (any, error) {
	return s.svc.History(ctx, s.actor, in.ID, in.Since, in.Limit)
}

func (s *srv) stats(ctx context.Context, _ emptyIn) (any, error) {
	return s.svc.Stats(ctx, s.actor)
}
