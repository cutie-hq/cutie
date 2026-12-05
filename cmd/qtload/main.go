// Command qtload drives a cutie server with concurrent agents and
// checks correctness while measuring latency.
//
// It creates a workload of dependency chains, then N agents loop
// claim → (read) → complete until all work is done. Afterwards it replays
// the server's event log to verify: every ticket completed exactly once,
// no ticket was claimed while another lease on it was live, and no ticket
// was claimed before all of its dependencies were done.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cutie-hq/cutie/internal/client"
)

type hist struct {
	mu sync.Mutex
	d  []time.Duration
}

func (h *hist) add(d time.Duration) { h.mu.Lock(); h.d = append(h.d, d); h.mu.Unlock() }

func (h *hist) report(name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.d) == 0 {
		return
	}
	slices.Sort(h.d)
	q := func(p float64) time.Duration { return h.d[min(len(h.d)-1, int(float64(len(h.d))*p))] }
	fmt.Printf("  %-10s n=%-7d p50=%-9s p90=%-9s p99=%-9s p99.9=%-9s max=%s\n",
		name, len(h.d), q(.50).Round(time.Microsecond), q(.90).Round(time.Microsecond), q(.99).Round(time.Microsecond),
		q(.999).Round(time.Microsecond), h.d[len(h.d)-1].Round(time.Microsecond))
}

func main() {
	url := flag.String("url", envOr("CUTIE_URL", "http://127.0.0.1:8080"), "server URL")
	token := flag.String("token", os.Getenv("CUTIE_TOKEN"), "ADMIN token for the target workspace")
	data := flag.String("data", os.Getenv("CUTIE_DATA"), "the server's data directory: agent tokens are minted there with qt admin token add (env CUTIE_DATA)")
	qt := flag.String("qt", "bin/qt", "the qt binary that mints agent tokens")
	agents := flag.Int("agents", 32, "concurrent agents")
	tickets := flag.Int("tickets", 5000, "tickets to create")
	chain := flag.Int("chain", 5, "dependency chain length (1 = independent tickets)")
	readers := flag.Int("readers", 0, "extra goroutines doing reads (get + ready query) during the run")
	readEvery := flag.Int("read-every", 1, "agents GET the ticket after claiming every Nth claim (0 = never)")
	verify := flag.Bool("verify", true, "verify invariants from the event log afterwards")
	ackLog := flag.String("ack-log", "", "append the id of every acknowledged complete to this file (crash testing)")
	project := flag.String("project", "LOAD", "project to create tickets on (created if missing)")
	flag.Parse()
	if *token == "" {
		fatal(errors.New("need -token (admin) or CUTIE_TOKEN"))
	}
	if *data == "" {
		fatal(errors.New("need -data or CUTIE_DATA: the server's data directory, where agent tokens are minted (tokens don't mint tokens)"))
	}
	ctx := context.Background()
	admin := client.New(*url, *token)
	var me struct {
		Workspace string `json:"workspace"`
	}
	fatal(admin.Do(ctx, "GET", "/v1/me", nil, &me))
	// A ticket needs a project and there is no default; make ours before the
	// cursor below, so the verified log holds only the run's events.
	var ps struct {
		Projects []struct {
			Prefix string `json:"prefix"`
		} `json:"projects"`
	}
	fatal(admin.Do(ctx, "GET", "/v1/projects", nil, &ps))
	if !slices.ContainsFunc(ps.Projects, func(p struct {
		Prefix string `json:"prefix"`
	}) bool {
		return strings.EqualFold(p.Prefix, *project)
	}) {
		fatal(admin.Do(ctx, "POST", "/v1/projects", map[string]string{"prefix": *project, "name": "load test"}, nil))
	}

	var since uint64
	{
		ch, err := admin.Changes(ctx, nil, 0, 0)
		fatal(err)
		since = ch.Cursor
	}

	// --- setup -------------------------------------------------------------
	fmt.Printf("creating %d tickets in chains of %d...\n", *tickets, *chain)
	start := time.Now()
	deps := map[string][]string{}
	var all []string
	type op = map[string]any
	var ops []op
	flush := func() {
		if len(ops) == 0 {
			return
		}
		var res struct {
			Refs map[string]string `json:"refs"`
		}
		fatal(admin.Do(ctx, "POST", "/v1/batch", map[string]any{"ops": ops}, &res))
		for i, o := range ops {
			id := res.Refs[o["ref"].(string)]
			all = append(all, id)
			if d, ok := o["depends_on"].([]string); ok {
				for _, ref := range d {
					deps[id] = append(deps[id], res.Refs[ref])
				}
			}
			_ = i
		}
		ops = ops[:0]
	}
	areas := []string{"area:api", "area:ui", "area:db", "area:infra"}
	for i := 0; i < *tickets; i++ {
		ref := fmt.Sprintf("$t%d", i)
		o := op{"op": "create", "ref": ref, "project": *project, "title": fmt.Sprintf("load ticket %d", i),
			"body": strings.Repeat("spec ", 20), "labels": []string{areas[i%len(areas)]}, "priority": rand.Intn(4)}
		// Chains never cross a batch boundary, so refs always resolve.
		if *chain > 1 && i%*chain != 0 && len(ops) > 0 {
			o["depends_on"] = []string{fmt.Sprintf("$t%d", i-1)}
		}
		ops = append(ops, o)
		if len(ops) >= 500 && (i+1)%*chain == 0 {
			flush()
		}
	}
	flush()
	fmt.Printf("  created %d in %s\n", len(all), time.Since(start).Round(time.Millisecond))

	toks := make([]string, *agents)
	for i := range toks {
		toks[i] = mint(*qt, *data, me.Workspace, fmt.Sprintf("load-agent-%d", i))
	}

	var ackMu sync.Mutex
	var ackF *os.File
	if *ackLog != "" {
		var err error
		ackF, err = os.OpenFile(*ackLog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		fatal(err)
		defer ackF.Close()
	}

	// --- run ---------------------------------------------------------------
	var hClaim, hComplete, hGet, hQuery, hEmpty hist
	var completed, emptyClaims atomic.Int64
	var bytesRead, reads atomic.Int64
	total := int64(len(all))
	stopReaders := make(chan struct{})
	var rwg sync.WaitGroup
	for i := 0; i < *readers; i++ {
		rwg.Add(1)
		go func() {
			defer rwg.Done()
			c := client.New(*url, toks[0])
			for {
				select {
				case <-stopReaders:
					return
				default:
				}
				id := all[rand.Intn(len(all))]
				t0 := time.Now()
				var raw json.RawMessage
				fatal(c.Do(ctx, "GET", "/v1/tickets/"+id, nil, &raw))
				hGet.add(time.Since(t0))
				bytesRead.Add(int64(len(raw)))
				reads.Add(1)
				t0 = time.Now()
				fatal(c.Do(ctx, "GET", "/v1/tickets?ready=true&limit=20&label=area:api", nil, nil))
				hQuery.add(time.Since(t0))
			}
		}()
	}

	fmt.Printf("running %d agents (+%d readers)...\n", *agents, *readers)
	start = time.Now()
	var wg sync.WaitGroup
	for i := 0; i < *agents; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := client.New(*url, toks[i])
			for n := 0; completed.Load() < total; n++ {
				t0 := time.Now()
				t, err := c.Claim(ctx, client.ClaimRequest{TTL: "10m"})
				d := time.Since(t0)
				fatal(err)
				if t == nil {
					hEmpty.add(d)
					emptyClaims.Add(1)
					time.Sleep(time.Millisecond) // waiting on a dependency
					continue
				}
				hClaim.add(d)
				if *readEvery > 0 && n%*readEvery == 0 {
					t0 = time.Now()
					var raw json.RawMessage
					fatal(c.Do(ctx, "GET", "/v1/tickets/"+t.ID, nil, &raw))
					hGet.add(time.Since(t0))
					bytesRead.Add(int64(len(raw)))
					reads.Add(1)
				}
				t0 = time.Now()
				_, err = c.Complete(ctx, t.ID, "")
				hComplete.add(time.Since(t0))
				fatal(err)
				if ackF != nil {
					ackMu.Lock()
					fmt.Fprintln(ackF, t.ID)
					ackF.Sync()
					ackMu.Unlock()
				}
				completed.Add(1)
			}
		}(i)
	}
	wg.Wait()
	close(stopReaders)
	rwg.Wait()
	el := time.Since(start)

	fmt.Printf("\ncompleted %d tickets in %s — %.0f tickets/s (%.0f writes/s)\n",
		completed.Load(), el.Round(time.Millisecond), float64(completed.Load())/el.Seconds(), 2*float64(completed.Load())/el.Seconds())
	fmt.Printf("client-observed latency (includes HTTP + loopback):\n")
	hClaim.report("claim")
	hEmpty.report("claim(none)")
	hComplete.report("complete")
	hGet.report("get")
	hQuery.report("query")
	if r := reads.Load(); r > 0 {
		avg := bytesRead.Load() / r
		fmt.Printf("default ticket read: %d bytes ≈ %d tokens\n", avg, avg/4)
	}

	if *verify {
		fmt.Println("\nverifying invariants from the event log...")
		if err := verifyLog(ctx, admin, since, all, deps); err != nil {
			fmt.Println("FAIL:", err)
			os.Exit(1)
		}
		fmt.Println("ok: every ticket completed exactly once; no double claims; no claim before its dependencies were done")
	}
}

func verifyLog(ctx context.Context, c *client.Client, since uint64, all []string, deps map[string][]string) error {
	want := map[string]bool{}
	for _, id := range all {
		want[id] = true
	}
	doneAt := map[string]uint64{}
	leased := map[string]string{}
	completions := map[string]int{}
	cursor := since
	for {
		ch, err := c.Changes(ctx, &cursor, 0, 1000)
		if err != nil {
			return err
		}
		for _, e := range ch.Events {
			if !want[e.ID] {
				continue
			}
			switch e.Type {
			case "lease.acquired":
				var p struct {
					Holder string `json:"holder"`
				}
				_ = json.Unmarshal(e.Data, &p)
				if h, ok := leased[e.ID]; ok {
					return fmt.Errorf("seq %d: %s claimed by %s while leased by %s", e.Seq, e.ID, p.Holder, h)
				}
				for _, d := range deps[e.ID] {
					if _, ok := doneAt[d]; !ok {
						return fmt.Errorf("seq %d: %s claimed before dependency %s was done", e.Seq, e.ID, d)
					}
				}
				leased[e.ID] = p.Holder
			case "lease.released", "lease.expired":
				delete(leased, e.ID)
			case "ticket.updated":
				var p struct {
					Status string `json:"status"`
				}
				_ = json.Unmarshal(e.Data, &p)
				if p.Status == "done" {
					completions[e.ID]++
					doneAt[e.ID] = e.Seq
				}
			}
		}
		if len(ch.Events) == 0 || ch.Cursor == cursor {
			break
		}
		cursor = ch.Cursor
	}
	var missing []string
	for _, id := range all {
		switch completions[id] {
		case 1:
		case 0:
			missing = append(missing, id)
		default:
			return fmt.Errorf("%s completed %d times", id, completions[id])
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Errorf("%d tickets never completed (e.g. %s)", len(missing), missing[0])
	}
	return nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func fatal(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "qtload:", err)
		os.Exit(1)
	}
}

// mint mints an agent's token with the server's qt admin, as an operator
// would: tokens don't mint tokens (T-169), so qtload runs where the
// server's data directory is.
func mint(qt, data, workspace, principal string) string {
	out, err := exec.Command(qt, "admin", "--data", data, "token", "add", workspace, principal, "--scope", "write").Output()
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
		fatal(fmt.Errorf("qt admin token add %s: %w", principal, err))
	}
	return res.Token
}
