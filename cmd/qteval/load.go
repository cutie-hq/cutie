package main

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/brendanstennett/quick-ticket/internal/client"
)

// ticket is one corpus ticket (eval/search/corpus/*.json, noise.json.gz).
type ticket struct {
	Key      string   `json:"key"`
	Title    string   `json:"title"`
	Body     string   `json:"body"`
	Labels   []string `json:"labels"`
	Status   string   `json:"status"`
	Priority int      `json:"priority"`
	Comments []struct {
		Body string `json:"body"`
	} `json:"comments"`
}

type corpus struct {
	real  []ticket // the realistic tickets: every case's target is one of these
	noise []ticket // domain noise: the realistic tickets' vocabulary, templated
}

// The load is fixed: these settle every ticket's id and position.
const (
	qtsimNoise        = 5000 // qtsim-style templated tickets on top of the files
	qtsimCommentShare = 0.2  // of them, the share with 1-3 templated comments
	loadSeed          = 70
	batchOps          = 500 // engine.MaxBatchOps
)

func readJSON(path string, v any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var r io.Reader = f
	if strings.HasSuffix(path, ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		defer gz.Close()
		r = gz
	}
	if err := json.NewDecoder(r).Decode(v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func readCorpus(data string) (*corpus, error) {
	files, err := filepath.Glob(filepath.Join(data, "corpus", "*.json"))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no corpus in %s/corpus", data)
	}
	sort.Strings(files)
	c := &corpus{}
	for _, f := range files {
		var ts []ticket
		if err := readJSON(f, &ts); err != nil {
			return nil, err
		}
		c.real = append(c.real, ts...)
	}
	if err := readJSON(filepath.Join(data, "noise.json.gz"), &c.noise); err != nil {
		return nil, err
	}
	return c, nil
}

type loadStats struct {
	Tickets  int `json:"tickets"`
	Comments int `json:"comments"`
}

// load creates every ticket in one seeded order (realistic, domain noise and
// qtsim noise interleaved), then the comments, and returns each realistic
// ticket's id by key.
func load(c *client.Client, co *corpus) (map[string]string, loadStats, error) {
	ctx := context.Background()
	var st loadStats
	if err := c.Do(ctx, "POST", "/v1/projects", map[string]string{"prefix": "EV", "name": "Eval"}, nil); err != nil {
		return nil, st, fmt.Errorf("create project: %w", err)
	}
	r := rand.New(rand.NewPCG(loadSeed, 1))
	type item struct{ src, i int } // src 0 realistic, 1 domain noise, 2 qtsim noise
	var items []item
	for i := range co.real {
		items = append(items, item{0, i})
	}
	for i := range co.noise {
		items = append(items, item{1, i})
	}
	for i := range qtsimNoise {
		items = append(items, item{2, i})
	}
	r.Shuffle(len(items), func(i, j int) { items[i], items[j] = items[j], items[i] })

	keys := map[string]string{}
	noiseIDs := make([]string, len(co.noise))
	var qtsimIDs []string
	create := func(t ticket) map[string]any {
		return map[string]any{"op": "create", "project": "EV", "title": t.Title, "body": t.Body,
			"priority": t.Priority, "labels": t.Labels, "status": t.Status}
	}
	for lo := 0; lo < len(items); lo += batchOps {
		hi := min(lo+batchOps, len(items))
		ops := make([]map[string]any, 0, hi-lo)
		for p := lo; p < hi; p++ {
			var op map[string]any
			switch it := items[p]; it.src {
			case 0:
				op = create(co.real[it.i])
				op["ref"] = "$r:" + co.real[it.i].Key
			case 1:
				op = create(co.noise[it.i])
				op["ref"] = fmt.Sprintf("$d:%d", it.i)
			default:
				op = qtsimTicket(r)
				op["op"], op["project"] = "create", "EV"
				op["ref"] = fmt.Sprintf("$q:%d", p)
			}
			ops = append(ops, op)
		}
		var res struct {
			Refs map[string]string `json:"refs"`
		}
		if err := c.Do(ctx, "POST", "/v1/batch", map[string]any{"ops": ops}, &res); err != nil {
			return nil, st, fmt.Errorf("batch %d-%d: %w", lo, hi, err)
		}
		for ref, id := range res.Refs {
			kind, rest, _ := strings.Cut(strings.TrimPrefix(ref, "$"), ":")
			switch kind {
			case "r":
				keys[rest] = id
			case "d":
				var i int
				fmt.Sscan(rest, &i)
				noiseIDs[i] = id
			default:
				qtsimIDs = append(qtsimIDs, id)
			}
		}
	}
	st.Tickets = len(items)

	// Comments after every ticket exists, in a fixed order: realistic, domain
	// noise, then qtsim noise (ids in string order, drawing from r).
	var ops []map[string]any
	flush := func() error {
		if len(ops) == 0 {
			return nil
		}
		err := c.Do(ctx, "POST", "/v1/batch", map[string]any{"ops": ops}, nil)
		st.Comments += len(ops)
		ops = ops[:0]
		return err
	}
	comment := func(id, body string) error {
		ops = append(ops, map[string]any{"op": "comment", "id": id, "body": body})
		if len(ops) == batchOps {
			return flush()
		}
		return nil
	}
	for _, t := range co.real {
		for _, cm := range t.Comments {
			if err := comment(keys[t.Key], cm.Body); err != nil {
				return nil, st, err
			}
		}
	}
	for i, t := range co.noise {
		for _, cm := range t.Comments {
			if err := comment(noiseIDs[i], cm.Body); err != nil {
				return nil, st, err
			}
		}
	}
	sort.Strings(qtsimIDs)
	for _, id := range qtsimIDs {
		if r.Float64() >= qtsimCommentShare {
			continue
		}
		for k := 1 + r.IntN(3); k > 0; k-- {
			if err := comment(id, pick(r, qtsimComments)); err != nil {
				return nil, st, err
			}
		}
	}
	if err := flush(); err != nil {
		return nil, st, err
	}
	return keys, st, nil
}

// qtsim's generator (cmd/qtsim), frozen here so the load never changes when
// qtsim does.
var (
	qtsimAreas = map[string][]string{
		"api":    {"ticket PATCH handler", "batch endpoint", "If-Match parsing", "error envelope", "field projection", "idempotency replay", "changes long-poll", "rate limiter", "CAS conflict response", "pagination cursor"},
		"engine": {"claim_next ordering", "lease expiry heap", "dependency counter", "undo journal", "label dictionary", "status transitions", "container readiness", "plan waves", "critical path", "roaring index rebuild"},
		"sync":   {"replica cache", "cursor reset handling", "JSONL truncation", "SSE reconnect", "watch hub ring", "backfill query", "since_ts validation", "replayer", "long-poll wakeups", "eviction wakeup"},
		"cli":    {"qt ls output", "qt claim flags", "config file loading", "JSON output mode", "qt batch -f", "shell completions", "qt watch formatting", "token prompt", "qt plan tree", "exit codes"},
		"mcp":    {"tool descriptions", "wait_for_changes", "session binding", "claim_next tool", "result truncation", "label hints", "batch tool schema", "error mapping", "streamable HTTP transport", "vocabulary resource"},
		"auth":   {"token hashing", "scope checks", "token rotation", "create-token command", "allowed_cidrs", "token expiry", "audit actor names", "workspace isolation", "bearer parsing", "revocation"},
		"deploy": {"OpenTofu VM module", "snapshot lifecycle rules", "cloud-init unit", "Docker image size", "backup verification", "WAL checkpointing", "metrics endpoint", "pprof opt-in", "log rotation", "restore runbook"},
		"web":    {"board drag and drop", "list virtualisation", "lease bar timing", "ticket sheet", "command palette", "dark theme", "keyboard shortcuts", "label picker", "status settings", "live indicator"},
	}
	qtsimKinds = map[string][]string{
		"bug":     {"{O} drops events after reconnect", "{O} returns 500 on an empty body", "Race in {O} under -race", "{O} leaks goroutines on shutdown", "{O} ignores context cancellation", "Off-by-one in {O}", "{O} panics on a negative cursor", "{O} double-counts after restart"},
		"feature": {"Add filtering to {O}", "Support {O} in batch", "Expose {O} over MCP", "Add metrics for {O}", "Make {O} configurable", "Show {O} in the CLI"},
		"chore":   {"Refactor {O}", "Clean up {O} tests", "Rename fields in {O}", "Remove dead code in {O}"},
		"perf":    {"Speed up {O}", "Cut allocations in {O}", "Benchmark {O} at 20k tickets", "Avoid lock contention in {O}"},
		"docs":    {"Document {O}", "Write a runbook for {O}", "Update design.md for {O}"},
	}
	qtsimContexts = []string{
		"running the chaos harness with kill -9 faults",
		"load testing 64 concurrent agents",
		"reviewing the replica after a restore",
		"an agent retried the same write three times",
		"the overnight backfill job",
		"triaging a report from the review agents",
	}
	qtsimAccepts = []string{
		"Done when the chaos run reports zero lost acks.",
		"Done when a regression test covers it and `make test` passes with -race.",
		"Done when p99 stays under 2 ms at 20k tickets.",
		"Done when `qt admin verify` matches projections to the event log.",
		"Done when the behaviour is documented in docs/design.md.",
	}
	qtsimComments = []string{
		"Picked this up; repro'd locally.",
		"LGTM after the rename.",
		"Pushed a fix, waiting on CI.",
		"Can't reproduce on main any more, closing unless it comes back.",
		"Blocked on the review of the previous change.",
		"Added a regression test that fails before the fix.",
		"This overlaps with the work in the epic, linking.",
		"Moved back to todo: the approach in the description doesn't hold up under -race.",
		"Benchmarked before and after; no measurable change.",
		"Handing off to review.",
	}
	qtsimStatuses = []string{"done", "done", "done", "done", "cancelled", "backlog", "todo", "todo", "in_progress", "in_review"}
)

func pick[T any](r *rand.Rand, xs []T) T { return xs[r.IntN(len(xs))] }

func sortedKeys(m map[string][]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func qtsimTicket(r *rand.Rand) map[string]any {
	area := pick(r, sortedKeys(qtsimAreas))
	kind := pick(r, sortedKeys(qtsimKinds))
	title := strings.Replace(pick(r, qtsimKinds[kind]), "{O}", pick(r, qtsimAreas[area]), 1)
	title = strings.ToUpper(title[:1]) + title[1:]
	return map[string]any{
		"title":    title,
		"body":     fmt.Sprintf("Seen while %s.\n\n%s", pick(r, qtsimContexts), pick(r, qtsimAccepts)),
		"priority": r.IntN(4),
		"labels":   []string{"area:" + area, "kind:" + kind},
		"status":   pick(r, qtsimStatuses),
	}
}
