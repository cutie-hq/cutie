package api_test

// Benchmarks for the basic ticket operations. They run on demand only, via
// `make bench` (see CLAUDE.md): plain `go test` never runs them, and all
// seeding happens inside each Benchmark func so `make test` pays nothing.
//
// Each op runs sequentially against a workspace seeded with seedTickets
// tickets, with the production durability default (sync full), so ns/op and
// the p50/p99 metrics are per-request latency. Load and concurrency are
// qtload's job. The database lives in b.TempDir(): where TMPDIR is tmpfs
// (Fedora's /tmp) fsync is free and writes measure CPU work only; set
// TMPDIR to a directory on disk to include fsync.

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/api"
	"github.com/brendanstennett/quick-ticket/internal/engine"
	"github.com/brendanstennett/quick-ticket/internal/model"
)

const (
	seedTickets = 5000
	seedChunk   = 500 // tickets per seeding command
)

type bench struct {
	*env
	a   model.Actor
	ids []string // seeded ticket ids, T-1 … T-seedTickets
}

// newBench is a workspace with project T and seedTickets tickets: ~60% done,
// ~10% in_progress, ~30% todo, priorities 0–3, area/kind labels, and
// dependency chains of 5 (each ticket depends on the one before it).
func newBench(b *testing.B) *bench {
	b.Helper()
	// The registry logs "workspace opened" through slog.Default, which
	// would land mid-line in the benchmark output and break benchstat.
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	b.Cleanup(func() { slog.SetDefault(prev) })
	e := newEnv(b)
	bn := &bench{env: e, a: model.Actor{Workspace: e.ws, Name: "agent-1", Scope: model.ScopeWrite}}
	areas := []string{"area:api", "area:web", "area:cli"}
	kinds := []string{"kind:bug", "kind:feature"}
	statuses := []string{"done", "done", "done", "done", "done", "done", "in_progress", "todo", "todo", "todo"}
	for start := 0; start < seedTickets; start += seedChunk {
		bn.write(b, func(tx *engine.Tx) (any, error) {
			for i := start; i < start+seedChunk; i++ {
				p := i % 4
				in := engine.CreateInput{
					Title:    fmt.Sprintf("seeded ticket %d", i),
					Body:     "Some body text so the ticket has a realistic size.",
					Status:   statuses[i%len(statuses)],
					Priority: &p,
					Labels:   []string{areas[i%len(areas)], kinds[i%len(kinds)]},
				}
				if i%5 != 0 {
					in.DependsOn = []string{model.FormatID("T", uint32(i))} // the previous ticket
				}
				if _, err := tx.Create(&in); err != nil {
					return nil, err
				}
			}
			return nil, nil
		})
	}
	for i := 1; i <= seedTickets; i++ {
		bn.ids = append(bn.ids, model.FormatID("T", uint32(i)))
	}
	return bn
}

func (bn *bench) write(b *testing.B, fn func(tx *engine.Tx) (any, error)) engine.Result {
	b.Helper()
	r, err := bn.svc.Write(context.Background(), bn.a, model.ScopeWrite, "", fn)
	if err != nil {
		b.Fatal(err)
	}
	return r
}

// topUp creates n more independent tickets in status, so an op that
// consumes tickets (claim_next, complete) never runs dry. It returns their
// ids. Called before the timer starts.
func (bn *bench) topUp(b *testing.B, n int, status string) []uint32 {
	b.Helper()
	var out []uint32
	for start := 0; start < n; start += seedChunk {
		bn.write(b, func(tx *engine.Tx) (any, error) {
			for i := start; i < min(start+seedChunk, n); i++ {
				p := 1
				r, err := tx.Create(&engine.CreateInput{Title: fmt.Sprintf("top-up %d", i), Status: status, Priority: &p, Labels: []string{"area:api"}})
				if err != nil {
					return nil, err
				}
				var num uint32
				if _, err := fmt.Sscanf(r.ID, "T-%d", &num); err != nil {
					return nil, err
				}
				out = append(out, num)
			}
			return nil, nil
		})
	}
	return out
}

// timed runs op b.N times, timing each call, and reports p50 and p99
// latency alongside ns/op.
func timed(b *testing.B, op func(i int)) {
	b.Helper()
	lat := make([]time.Duration, b.N)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		t0 := time.Now()
		op(i)
		lat[i] = time.Since(t0)
	}
	b.StopTimer()
	slices.Sort(lat)
	b.ReportMetric(float64(lat[len(lat)/2].Nanoseconds()), "p50-ns")
	b.ReportMetric(float64(lat[min(len(lat)-1, len(lat)*99/100)].Nanoseconds()), "p99-ns")
}

func BenchmarkCreate(b *testing.B) {
	bn := newBench(b)
	ctx := context.Background()
	timed(b, func(i int) {
		p := i % 4
		in := engine.CreateInput{Title: "new ticket", Priority: &p, Labels: []string{"area:api", "kind:feature"}}
		if _, err := bn.svc.Write(ctx, bn.a, model.ScopeWrite, "", func(tx *engine.Tx) (any, error) {
			return tx.Create(&in)
		}); err != nil {
			b.Fatal(err)
		}
	})
}

func BenchmarkGet(b *testing.B) {
	bn := newBench(b)
	ctx := context.Background()
	timed(b, func(i int) {
		if _, err := bn.svc.Get(ctx, bn.a, bn.ids[i%len(bn.ids)], engine.DefaultFields); err != nil {
			b.Fatal(err)
		}
	})
}

func BenchmarkQuery(b *testing.B) {
	bn := newBench(b)
	ctx := context.Background()
	q, err := api.ParseQuery(url.Values{"status": {"todo"}, "label": {"area:api"}})
	if err != nil {
		b.Fatal(err)
	}
	timed(b, func(int) {
		res, err := bn.svc.Query(ctx, bn.a, q)
		if err != nil {
			b.Fatal(err)
		}
		if len(res.Items) == 0 {
			b.Fatal("query matched nothing")
		}
	})
}

func BenchmarkUpdate(b *testing.B) {
	bn := newBench(b)
	ctx := context.Background()
	timed(b, func(i int) {
		title := fmt.Sprintf("renamed %d", i)
		n := uint32(i%seedTickets) + 1
		if _, err := bn.svc.Write(ctx, bn.a, model.ScopeWrite, "", func(tx *engine.Tx) (any, error) {
			return tx.Update(n, &engine.UpdateInput{Title: &title})
		}); err != nil {
			b.Fatal(err)
		}
	})
}

func BenchmarkClaimNext(b *testing.B) {
	bn := newBench(b)
	bn.topUp(b, b.N, "todo")
	ctx := context.Background()
	timed(b, func(int) {
		r, err := bn.svc.Write(ctx, bn.a, model.ScopeWrite, "", func(tx *engine.Tx) (any, error) {
			return tx.Claim(&engine.ClaimInput{})
		})
		if err != nil {
			b.Fatal(err)
		}
		if r.Value.(*engine.ClaimResult).Ticket == nil {
			b.Fatal("claim_next found no work")
		}
	})
}

func BenchmarkComplete(b *testing.B) {
	bn := newBench(b)
	ns := bn.topUp(b, b.N, "in_progress")
	ctx := context.Background()
	timed(b, func(i int) {
		if _, err := bn.svc.Write(ctx, bn.a, model.ScopeWrite, "", func(tx *engine.Tx) (any, error) {
			return tx.Complete(ns[i], nil)
		}); err != nil {
			b.Fatal(err)
		}
	})
}

// httpDo sends one request with the agent's token, drains the body and
// checks the status; the client never decodes JSON, so the time is the
// round trip plus the server's work.
func (bn *bench) httpDo(b *testing.B, method, path, body string, want int) {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, bn.srv.URL+path, rd)
	if err != nil {
		b.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+bn.agent)
	res, err := bn.srv.Client().Do(req)
	if err != nil {
		b.Fatal(err)
	}
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != want {
		b.Fatalf("%s %s = %d, want %d: %s", method, path, res.StatusCode, want, raw)
	}
}

func BenchmarkHTTPGet(b *testing.B) {
	bn := newBench(b)
	timed(b, func(i int) {
		bn.httpDo(b, "GET", "/v1/tickets/"+bn.ids[i%len(bn.ids)], "", 200)
	})
}

func BenchmarkHTTPClaimNext(b *testing.B) {
	bn := newBench(b)
	bn.topUp(b, b.N, "todo")
	timed(b, func(int) {
		bn.httpDo(b, "POST", "/v1/claim", "{}", 200)
	})
}
