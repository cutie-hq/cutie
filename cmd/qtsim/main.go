// Command qtsim fills a workspace with realistic tickets and runs a busy team
// of paced agents against it, so the web UI has something alive to show in
// development. It is a demo driver, not a load test (see qtload for that).
//
//	qtsim -url http://127.0.0.1:8080 -token $ADMIN_TOKEN -tickets 5000 -agents 24
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"time"

	"github.com/cutie-hq/cutie/internal/client"
)

var areas = map[string][]string{
	"api":    {"ticket PATCH handler", "batch endpoint", "If-Match parsing", "error envelope", "field projection", "idempotency replay", "changes long-poll", "rate limiter", "CAS conflict response", "pagination cursor"},
	"engine": {"claim_next ordering", "lease expiry heap", "dependency counter", "undo journal", "label dictionary", "status transitions", "container readiness", "plan waves", "critical path", "roaring index rebuild"},
	"sync":   {"replica cache", "cursor reset handling", "JSONL truncation", "SSE reconnect", "watch hub ring", "backfill query", "since_ts validation", "replayer", "long-poll wakeups", "eviction wakeup"},
	"cli":    {"qt ls output", "qt claim flags", "config file loading", "JSON output mode", "qt batch -f", "shell completions", "qt watch formatting", "token prompt", "qt plan tree", "exit codes"},
	"mcp":    {"tool descriptions", "wait_for_changes", "session binding", "claim_next tool", "result truncation", "label hints", "batch tool schema", "error mapping", "streamable HTTP transport", "vocabulary resource"},
	"auth":   {"token hashing", "scope checks", "token rotation", "create-token command", "allowed_cidrs", "token expiry", "audit actor names", "workspace isolation", "bearer parsing", "revocation"},
	"deploy": {"OpenTofu VM module", "snapshot lifecycle rules", "cloud-init unit", "Docker image size", "backup verification", "WAL checkpointing", "metrics endpoint", "pprof opt-in", "log rotation", "restore runbook"},
	"web":    {"board drag and drop", "list virtualisation", "lease bar timing", "ticket sheet", "command palette", "dark theme", "keyboard shortcuts", "label picker", "status settings", "live indicator"},
}

var kinds = map[string][]string{
	"bug":     {"{O} drops events after reconnect", "{O} returns 500 on an empty body", "Race in {O} under -race", "{O} leaks goroutines on shutdown", "{O} ignores context cancellation", "Off-by-one in {O}", "{O} panics on a negative cursor", "{O} double-counts after restart"},
	"feature": {"Add filtering to {O}", "Support {O} in batch", "Expose {O} over MCP", "Add metrics for {O}", "Make {O} configurable", "Show {O} in the CLI"},
	"chore":   {"Refactor {O}", "Clean up {O} tests", "Rename fields in {O}", "Remove dead code in {O}"},
	"perf":    {"Speed up {O}", "Cut allocations in {O}", "Benchmark {O} at 20k tickets", "Avoid lock contention in {O}"},
	"docs":    {"Document {O}", "Write a runbook for {O}", "Update design.md for {O}"},
}

var contexts = []string{
	"running the chaos harness with kill -9 faults",
	"load testing 64 concurrent agents",
	"reviewing the replica after a restore",
	"an agent retried the same write three times",
	"the overnight backfill job",
	"triaging a report from the review agents",
}

var accepts = []string{
	"Done when the chaos run reports zero lost acks.",
	"Done when a regression test covers it and `make test` passes with -race.",
	"Done when p99 stays under 2 ms at 20k tickets.",
	"Done when `qt admin verify` matches projections to the event log.",
	"Done when the behaviour is documented in docs/design.md.",
}

var humans = []string{"brendan", "maya", "jon"}

// names are the agents' names, one per agent before they repeat with a suffix.
var names = []string{"ada", "bo", "cy", "dee", "eli", "fay", "gus", "hal", "ivy", "jo", "kai", "lu", "max",
	"nia", "oz", "pip", "quinn", "rae", "sol", "tess", "uma", "vic", "wes", "xan", "yui", "zed"}

func pick[T any](r *rand.Rand, xs []T) T { return xs[r.IntN(len(xs))] }

func keys(m map[string][]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	// Stable order so a seed reproduces the same data.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// newTicket returns create fields for one plausible engineering ticket.
func newTicket(r *rand.Rand) map[string]any {
	area := pick(r, keys(areas))
	kind := pick(r, keys(kinds))
	title := strings.Replace(pick(r, kinds[kind]), "{O}", pick(r, areas[area]), 1)
	if !strings.HasPrefix(title, "qt ") && !strings.Contains(strings.Fields(title)[0], "_") {
		title = strings.ToUpper(title[:1]) + title[1:]
	}
	x := r.Float64()
	prio := 2
	switch {
	case x < 0.03:
		prio = 0
	case x < 0.18:
		prio = 1
	case x >= 0.78:
		prio = 3
	}
	labels := []string{"area:" + area, "kind:" + kind}
	if r.Float64() < 0.1 {
		labels = append(labels, "risk:high")
	}
	if r.Float64() < 0.05 {
		labels = append(labels, "needs:design")
	}
	return map[string]any{
		"title":    title,
		"body":     fmt.Sprintf("Seen while %s.\n\n%s", pick(r, contexts), pick(r, accepts)),
		"priority": prio,
		"labels":   labels,
	}
}

func main() {
	url := flag.String("url", envOr("CUTIE_URL", "http://127.0.0.1:8080"), "server URL")
	token := flag.String("token", os.Getenv("CUTIE_TOKEN"), "ADMIN token for the workspace")
	data := flag.String("data", os.Getenv("CUTIE_DATA"), "the server's data directory: agent tokens are minted there with qt admin token add (env CUTIE_DATA)")
	qt := flag.String("qt", "bin/qt", "the qt binary that mints agent tokens")
	tickets := flag.Int("tickets", 5000, "tickets to seed (0 = none)")
	agents := flag.Int("agents", 24, "simulated agents (two thirds implement, one third review), plus one commander holding many leases")
	speed := flag.Float64("speed", 1, "time multiplier for agent pacing")
	seedOnly := flag.Bool("seed-only", false, "seed and exit without running agents")
	seed := flag.Uint64("seed", 20261106, "random seed for the generated data")
	flag.Parse()
	if *token == "" {
		fatal(fmt.Errorf("an admin token is required (-token or CUTIE_TOKEN)"))
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	admin := client.New(*url, *token)
	var me struct {
		Workspace string `json:"workspace"`
	}
	fatal(admin.Do(ctx, "GET", "/v1/me", nil, &me))
	tokens := minter{qt: *qt, data: *data, workspace: me.Workspace}
	r := rand.New(rand.NewPCG(*seed, 1))
	projects, err := ensureProjects(ctx, admin)
	fatal(err)
	// Seeding assigns tickets to the humans before any token acting as them
	// (their agents', below) has written: make them members first, since
	// assigning a non-member is refused (T-128).
	for _, h := range humans {
		fatal(admin.Do(ctx, "POST", "/v1/members", map[string]string{"principal": h}, nil))
	}

	if *tickets > 0 {
		start := time.Now()
		fatal(seedTickets(ctx, admin, r, *tickets, projects))
		fmt.Printf("seeded %d tickets in %s\n", *tickets, time.Since(start).Round(time.Millisecond))
	}
	if *seedOnly || *agents == 0 {
		return
	}
	if *data == "" {
		fatal(fmt.Errorf("agents need the server's data directory (-data or CUTIE_DATA) to mint their tokens"))
	}

	var wg sync.WaitGroup
	for i := 0; i < *agents; i++ {
		role, name := "impl", names[i%len(names)]
		if i%3 == 2 {
			role = "review"
		}
		agentName := fmt.Sprintf("%s-%s", role, name)
		if i >= len(names) {
			agentName = fmt.Sprintf("%s-%d", agentName, i)
		}
		// Each worker runs on a named token of one of the humans, as a
		// person's agents do (T-190): its leases carry holder = the human,
		// agent = its name, so the Agent View shows the owner (T-202). Owners
		// go round by threes, the role cycle, so each human runs both roles.
		owner := humans[(i/3)%len(humans)]
		c := client.New(*url, tokens.mint(owner, agentName))
		wg.Add(1)
		go func(seed uint64) {
			defer wg.Done()
			(&agent{c: c, name: agentName, owner: owner, role: role, speed: *speed, r: rand.New(rand.NewPCG(seed, 2))}).run(ctx)
		}(*seed + uint64(i))
	}
	// The commander and the triage bot stay their own principals on unnamed
	// tokens, so the floor also shows a bare-principal desk.
	cmd := client.New(*url, tokens.mint("commander", ""))
	wg.Add(1)
	go func() {
		defer wg.Done()
		(&agent{c: cmd, name: "commander", role: "commander", speed: *speed, r: rand.New(rand.NewPCG(*seed, 4))}).command(ctx)
	}()
	triage := client.New(*url, tokens.mint("triage-bot", ""))
	wg.Add(1)
	go func() {
		defer wg.Done()
		runTriage(ctx, triage, *speed, *agents, rand.New(rand.NewPCG(*seed, 3)), projects)
	}()
	fmt.Printf("%d agents, a commander and a triage bot are working at %g× (ctrl-c to stop)\n", *agents, *speed)
	wg.Wait()
}

// ensureProjects returns the workspace's project prefixes, first creating
// PLAT and OPS when it has none (a new workspace has no default project).
func ensureProjects(ctx context.Context, c *client.Client) ([]string, error) {
	var res struct {
		Projects []struct {
			Prefix string `json:"prefix"`
		} `json:"projects"`
	}
	if err := c.Do(ctx, "GET", "/v1/projects", nil, &res); err != nil {
		return nil, err
	}
	if len(res.Projects) == 0 {
		for _, p := range [][2]string{{"PLAT", "Platform"}, {"OPS", "Operations"}} {
			if err := c.Do(ctx, "POST", "/v1/projects", map[string]string{"prefix": p[0], "name": p[1]}, nil); err != nil {
				return nil, fmt.Errorf("create project %s: %w", p[0], err)
			}
		}
		return []string{"PLAT", "OPS"}, nil
	}
	out := make([]string, len(res.Projects))
	for i, p := range res.Projects {
		out[i] = p.Prefix
	}
	return out, nil
}

// seedProject is ticket i's project: the first, with runs of 50 on the
// second, so an epic's children mostly share its project and the
// dependencies between runs cross projects.
func seedProject(projects []string, i int) string {
	if len(projects) > 1 && (i/50)%7 == 3 {
		return projects[1]
	}
	return projects[0]
}

// seedTickets creates n tickets in batches. Older tickets are mostly done;
// newer ones fill the backlog and todo, with dependency chains on earlier work.
// About 1 in 40 becomes an epic over the tickets that follow it.
func seedTickets(ctx context.Context, c *client.Client, r *rand.Rand, n int, projects []string) error {
	ids := make([]string, n) // index → ticket id once its batch has committed
	for lo := 0; lo < n; lo += 500 {
		hi := min(lo+500, n)
		ops := make([]map[string]any, hi-lo)
		status := make([]string, hi-lo)
		for i := lo; i < hi; i++ {
			ops[i-lo] = newTicket(r)
			status[i-lo] = seedStatus(r, float64(i)/float64(n))
		}
		epic, sibling := seedEpics(r, ops, status, lo)
		for i := lo; i < hi; i++ {
			op, st := ops[i-lo], status[i-lo]
			op["op"], op["status"], op["project"] = "create", st, seedProject(projects, i)
			if epic[i] {
				// Epics have their own refs, so the dependency rule below never targets one.
				op["ref"] = fmt.Sprintf("$e%d", i)
			} else {
				op["ref"] = fmt.Sprintf("$%d", i)
			}
			if st == "done" || st == "in_progress" || r.Float64() < 0.25 {
				op["assignee"] = pick(r, humans)
			}
			if epic[i] || st == "done" || st == "cancelled" {
				continue
			}
			var deps []string
			if i > 20 && r.Float64() < 0.18 {
				for k := 1 + r.IntN(3); k > 0; k-- {
					j := max(0, i-1-r.IntN(200))
					switch {
					case j >= lo && epic[j]:
					case ids[j] != "":
						deps = append(deps, ids[j])
					case j >= lo:
						deps = append(deps, fmt.Sprintf("$%d", j))
					}
				}
			}
			if j, ok := sibling[i]; ok {
				deps = append(deps, fmt.Sprintf("$%d", j))
			}
			if len(deps) > 0 {
				op["depends_on"] = dedupe(deps)
			}
		}
		var res struct {
			Refs map[string]string `json:"refs"`
		}
		if err := c.Do(ctx, "POST", "/v1/batch", map[string]any{"ops": ops}, &res); err != nil {
			return fmt.Errorf("batch %d-%d: %w", lo, hi, err)
		}
		for ref, id := range res.Refs {
			var i int
			if _, err := fmt.Sscanf(ref, "$%d", &i); err == nil {
				ids[i] = id
			}
		}
	}
	return nil
}

func seedStatus(r *rand.Rand, frac float64) string {
	x := r.Float64()
	status := "backlog"
	switch {
	case frac < 0.2:
		status = map[bool]string{true: "done", false: "backlog"}[x < 0.85]
		if x >= 0.85 && x < 0.9 {
			status = "cancelled"
		}
	case frac < 0.85:
		switch {
		case x < 0.2:
			status = "done"
		case x < 0.22:
			status = "cancelled"
		case x < 0.25:
			status = "todo"
		}
	case x < 0.25:
		status = "todo"
	}
	if status == "todo" && r.Float64() < 0.04 {
		status = map[bool]string{true: "in_progress", false: "in_review"}[r.Float64() < 0.6]
	}
	return status
}

var epicTitles = []string{"%s hardening", "%s v2", "Faster %s", "%s cleanup", "Observability for %s", "Rework %s", "%s for agents", "%s at 20k tickets"}

// seedEpics turns about 1 in 40 tickets of a batch into epics over the next
// 4–12 tickets, all within the batch so parents resolve by ref. About a fifth
// nest under the previous epic (three levels at most), and some children wait
// on an earlier sibling (returned as child → sibling index). An epic is todo
// while any child is open, done otherwise.
func seedEpics(r *rand.Rand, ops []map[string]any, status []string, lo int) (epic map[int]bool, sibling map[int]int) {
	epic, sibling = map[int]bool{}, map[int]int{}
	hi := lo + len(ops)
	parented := map[int]bool{}
	depth := map[int]int{}
	kids := map[int][]int{}
	var order []int
	prev := -1
	for e := lo; e < hi-4; e++ {
		if e <= 20 || parented[e] || r.Float64() >= 1.0/40 {
			continue
		}
		epic[e] = true
		order = append(order, e)
		op := ops[e-lo]
		labels := op["labels"].([]string)
		area := strings.TrimPrefix(labels[0], "area:")
		kept := []string{labels[0], "kind:epic"}
		for _, l := range labels[1:] {
			if !strings.HasPrefix(l, "kind:") {
				kept = append(kept, l)
			}
		}
		op["labels"] = kept
		t := fmt.Sprintf(pick(r, epicTitles), area)
		op["title"] = strings.ToUpper(t[:1]) + t[1:]
		depth[e] = 1
		if prev >= 0 && e-prev < 60 && depth[prev] < 3 && r.Float64() < 0.2 {
			op["parent"] = fmt.Sprintf("$e%d", prev)
			depth[e] = depth[prev] + 1
			kids[prev] = append(kids[prev], e)
		}
		want, last := 4+r.IntN(9), -1
		for i := e + 1; i < hi && len(kids[e]) < want; i++ {
			if parented[i] {
				continue
			}
			parented[i] = true
			ops[i-lo]["parent"] = fmt.Sprintf("$e%d", e)
			kids[e] = append(kids[e], i)
			if last >= 0 && r.Float64() < 0.35 {
				sibling[i] = last
			}
			last = i
		}
		prev = e
	}
	// Children picked later may themselves become epics; they keep their ref.
	for i := range sibling {
		if epic[i] || epic[sibling[i]] {
			delete(sibling, i)
		}
	}
	// Deepest first: a sub-epic always comes after its parent.
	for k := len(order) - 1; k >= 0; k-- {
		e := order[k]
		status[e-lo] = "done"
		for _, c := range kids[e] {
			if s := status[c-lo]; s != "done" && s != "cancelled" {
				status[e-lo] = "todo"
			}
		}
	}
	return epic, sibling
}

func dedupe(xs []string) []string {
	seen := map[string]bool{}
	out := xs[:0]
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// minter mints agent tokens with the server's qt admin, as an operator
// would: tokens don't mint tokens (T-169), so this runs where the server's
// data directory is. A name ("" for none) is the agent identity the token's
// leases carry.
type minter struct{ qt, data, workspace string }

func (m minter) mint(principal, name string) string {
	args := []string{"admin", "--data", m.data, "token", "add", m.workspace, principal, "--scope", "write"}
	if name != "" {
		args = append(args, "--name", name)
	}
	out, err := exec.Command(m.qt, args...).Output()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		err = fmt.Errorf("%w: %s", err, ee.Stderr)
	}
	var res struct {
		Token string `json:"token"`
	}
	if err == nil {
		err = json.Unmarshal(out, &res)
	}
	if err != nil {
		fatal(fmt.Errorf("qt admin token add %s %s: %w", principal, name, err))
	}
	return res.Token
}

type agent struct {
	c     *client.Client
	name  string
	owner string // the human its token acts as (workers only)
	role  string
	speed float64
	r     *rand.Rand
}

func (a *agent) d(lo, hi time.Duration) time.Duration {
	return time.Duration((float64(lo) + a.r.Float64()*float64(hi-lo)) / a.speed)
}

// lease is the length of one claim's lease. Like a real agent's it lasts
// minutes and -speed doesn't shorten it: 5–15 m, around the server default.
func (a *agent) lease() time.Duration {
	return time.Duration(5+a.r.IntN(11)) * time.Minute
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// run loops: claim from this role's queue, heartbeat while "working", then
// hand the ticket on. Some runs "crash": they hold a short lease, never
// heartbeat, and the agent moves on as a restarted worker would, so the lease
// lapses on the board a minute or two later.
func (a *agent) run(ctx context.Context) {
	queue := map[string]string{"impl": "todo", "review": "in_review"}[a.role]
	work := map[string][2]time.Duration{"impl": {20 * time.Second, 90 * time.Second}, "review": {10 * time.Second, 40 * time.Second}}[a.role]
	for sleep(ctx, a.d(200*time.Millisecond, time.Second)) {
		crash := a.r.Float64() < 0.04
		ttl := a.lease()
		if crash {
			ttl = time.Minute + time.Duration(a.r.IntN(61))*time.Second
		}
		// An implement agent first resumes work a stopped qtsim left in
		// in_progress: a lapsed lease never moves the ticket. Seeded
		// in_progress tickets are the humans', so it takes unassigned ones only.
		var t *client.Ticket
		var err error
		if a.role == "impl" {
			t, err = a.c.Claim(ctx, client.ClaimRequest{Status: "in_progress", Assignee: "-", TTL: ttl.String()})
		}
		resumed := t != nil
		if !resumed {
			t, err = a.c.Claim(ctx, client.ClaimRequest{Status: queue, TTL: ttl.String()})
		}
		if err != nil || t == nil {
			if !sleep(ctx, a.d(1500*time.Millisecond, 3500*time.Millisecond)) {
				return
			}
			continue
		}
		if crash {
			continue
		}
		if a.role == "impl" && !resumed { // start work as a worker does: move it to in_progress, keeping the lease
			_ = a.c.Do(ctx, "POST", "/v1/tickets/"+t.ID+"/advance", map[string]any{"to": "in_progress", "hold": true}, nil)
		}
		until := time.Now().Add(a.d(work[0], work[1]))
		for time.Now().Before(until) {
			if !sleep(ctx, min(a.d(10*time.Second, 30*time.Second), ttl/3, time.Until(until))) {
				return
			}
			if time.Now().Before(until) {
				_ = a.c.Do(ctx, "POST", "/v1/tickets/"+t.ID+"/heartbeat", nil, nil)
			}
		}
		a.finish(ctx, t)
	}
}

// command plays a commander session (T-187): it holds a lease on every
// ticket it drives, usually 4–6 and now and then 15–20, and moves each on
// with hold (todo → in_progress → in_review), completing it from review.
// So the Agent View has a desk with many leases across several statuses.
func (a *agent) command(ctx context.Context) {
	type held struct {
		id, status string
		ttl        time.Duration
		renew      time.Time
	}
	var hs []held
	target, surgeUntil := 5, time.Time{}
	next := map[string]string{"todo": "in_progress", "in_progress": "in_review"}
	drop := func(i int) { hs = append(hs[:i], hs[i+1:]...) }
	// gone: the server refused the request (a 4xx: no lease, another
	// holder, no ticket), so the lease is no longer ours. A transport error
	// or a 5xx (the server restarting) keeps it to retry: forgetting a live
	// lease strands it.
	gone := func(err error) bool {
		var e *client.Error
		return errors.As(err, &e) && e.Status < 500
	}
	for sleep(ctx, a.d(800*time.Millisecond, 2500*time.Millisecond)) {
		now := time.Now()
		if now.After(surgeUntil) {
			target, surgeUntil = 4+a.r.IntN(3), time.Time{}
			if a.r.Float64() < 0.04 {
				target, surgeUntil = 15+a.r.IntN(6), now.Add(a.d(time.Minute, time.Minute))
			}
		}
		for i := len(hs) - 1; i >= 0; i-- {
			if now.Before(hs[i].renew) {
				continue
			}
			if err := a.c.Do(ctx, "POST", "/v1/tickets/"+hs[i].id+"/heartbeat", nil, nil); err != nil {
				if gone(err) {
					drop(i)
				}
				continue
			}
			hs[i].renew = now.Add(min(a.d(10*time.Second, 30*time.Second), hs[i].ttl/3))
		}
		if len(hs) < target && a.r.Float64() < 0.6 {
			ttl := a.lease()
			if t, err := a.c.Claim(ctx, client.ClaimRequest{Status: "todo", TTL: ttl.String()}); err == nil && t != nil {
				hs = append(hs, held{id: t.ID, status: "todo", ttl: ttl, renew: now.Add(ttl / 3)})
			}
			continue
		}
		if len(hs) == 0 {
			continue
		}
		i := a.r.IntN(len(hs))
		if len(hs) > target { // past a surge: finish work first
			for j, h := range hs {
				if h.status == "in_review" {
					i = j
					break
				}
			}
		}
		h := hs[i]
		to, ok := next[h.status]
		if !ok {
			if _, err := a.c.Complete(ctx, h.id, ""); err == nil || gone(err) {
				drop(i)
			}
			continue
		}
		if err := a.c.Do(ctx, "POST", "/v1/tickets/"+h.id+"/advance", map[string]any{"to": to, "hold": true}, nil); err != nil {
			if gone(err) {
				drop(i)
			}
			continue
		}
		hs[i].status = to
	}
}

func (a *agent) finish(ctx context.Context, t *client.Ticket) {
	// Each stage ends with its outcome comment, as the stage skills do
	// (T-224): the desk's score counts the passed ones (T-203). The
	// commander posts none; its workers do.
	outcome := func(result, body string) {
		_ = a.c.Do(ctx, "POST", "/v1/tickets/"+t.ID+"/comments", map[string]string{"body": body, "outcome": result}, nil)
	}
	set := func(fields map[string]any) {
		_ = a.c.Do(ctx, "PATCH", "/v1/tickets/"+t.ID, fields, nil)
	}
	if a.role == "impl" {
		outcome("passed", fmt.Sprintf("Opened PR #%d. Tests pass locally with -race.", 1200+a.r.IntN(900)))
		fields := map[string]any{"status": "in_review"}
		if t.Assignee == "" {
			// The agent's owner: an agent name is not a member, and only
			// members can be assigned (T-128).
			fields["assignee"] = a.owner
		}
		set(fields)
		return
	}
	if a.r.Float64() < 0.82 {
		outcome("passed", "Reviewed: clean.")
		_, _ = a.c.Complete(ctx, t.ID, "")
		return
	}
	outcome("failed", "Changes requested: the new path needs a regression test before this can merge.")
	set(map[string]any{"status": "todo"})
}

// runTriage keeps about three ready tickets per agent, fed from the backlog
// (most urgent first, via claim), and files new tickets at about the rate the
// team finishes them, so the backlog doesn't drain. It counts ready, not todo:
// blocked todo tickets would otherwise hold the target while the agents idle.
func runTriage(ctx context.Context, c *client.Client, speed float64, agents int, r *rand.Rand, projects []string) {
	for sleep(ctx, time.Duration((1+r.Float64())*float64(time.Second)/speed)) {
		var stats struct {
			Ready int `json:"ready"`
		}
		if c.Do(ctx, "GET", "/v1/stats", nil, &stats) == nil {
			for n := min(3*agents-stats.Ready, 4); n > 0; n-- {
				t, err := c.Claim(ctx, client.ClaimRequest{Status: "backlog", TTL: "5s"})
				if err != nil || t == nil {
					break
				}
				_ = c.Do(ctx, "PATCH", "/v1/tickets/"+t.ID, map[string]any{"status": "todo"}, nil)
			}
		}
		// agents/70 new tickets per tick on average, more than one past 70
		// agents, so arrivals keep up with the team at any size.
		for n := float64(agents) / 70; n > 0 && (n >= 1 || r.Float64() < n); n-- {
			t := newTicket(r)
			t["project"] = projects[0]
			if len(projects) > 1 && r.Float64() < 0.15 {
				t["project"] = pick(r, projects[1:])
			}
			_, _ = c.Create(ctx, t)
		}
	}
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func fatal(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "qtsim:", err)
		os.Exit(1)
	}
}
