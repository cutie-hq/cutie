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
//
// BenchmarkSearch has its own, larger seed (searchTickets tickets with
// searchComments comments) because search cost depends on how many tickets
// each word matches; BenchmarkCommentAdd adds a ticket with a long comment
// thread to the standard seed.

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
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
	bn := newEmptyBench(b)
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

// newEmptyBench is a workspace with project T and no tickets.
func newEmptyBench(b *testing.B) *bench {
	b.Helper()
	// The registry logs "workspace opened" through slog.Default, which
	// would land mid-line in the benchmark output and break benchstat.
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	b.Cleanup(func() { slog.SetDefault(prev) })
	e := newEnv(b)
	return &bench{env: e, a: model.Actor{Workspace: e.ws, Name: "agent-1", Scope: model.ScopeWrite}}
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
func timed(b *testing.B, op func(i int)) { timedAfter(b, op, nil) }

// timedAfter is timed with an untimed after(i) following each op, to undo
// what op did so that every iteration starts from the same state.
func timedAfter(b *testing.B, op, after func(i int)) {
	b.Helper()
	lat := make([]time.Duration, b.N)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		t0 := time.Now()
		op(i)
		lat[i] = time.Since(t0)
		if after != nil {
			b.StopTimer()
			after(i)
			b.StartTimer()
		}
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

// --- full-text search and comments --------------------------------------

const (
	searchTickets  = 20000
	searchComments = 3 // per ticket: 60,000 in all
)

// textGen writes deterministic filler text. Filler words are made-up
// syllable words drawn with a Zipf distribution (a few common, a long
// tail), and none starts with a letter a benchmark query starts with
// (s, e, n), so only the words planted on purpose match.
type textGen struct {
	r     *rand.Rand
	zipf  *rand.Zipf
	vocab []string
}

func newTextGen() *textGen {
	r := rand.New(rand.NewPCG(63, 1))
	cons, vows := "bdfgklmprtv", "aeiou"
	vocab := make([]string, 4000)
	for i := range vocab {
		w := make([]byte, 0, 8)
		for range 2 + r.IntN(2) {
			w = append(w, cons[r.IntN(len(cons))], vows[r.IntN(len(vows))])
		}
		vocab[i] = string(w)
	}
	return &textGen{r: r, zipf: rand.NewZipf(r, 1.1, 1, uint64(len(vocab)-1)), vocab: vocab}
}

// words returns n filler words separated by spaces.
func (g *textGen) words(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = g.vocab[g.zipf.Uint64()]
	}
	return out
}

// plant puts w at a random position among ws.
func (g *textGen) plant(ws []string, w string) []string {
	i := g.r.IntN(len(ws) + 1)
	return append(ws[:i], append([]string{w}, ws[i:]...)...)
}

// maybe plants one of ws with probability p.
func (g *textGen) maybe(dst []string, p float64, ws ...string) []string {
	if g.r.Float64() < p {
		return g.plant(dst, ws[g.r.IntN(len(ws))])
	}
	return dst
}

// newSearchBench seeds searchTickets tickets, each with searchComments
// comments of 25–60 words (~150–400 bytes). Planted words, each in a
// ticket's title, body or comments independently:
//   - "session" in ~32% of tickets, an "expir…" word in ~30%: the
//     two-word search matches ~10%;
//   - a "ser…" word (server, service, serializer) in ~43%: the broad
//     prefix matches ~8,500 tickets, under SearchCap;
//   - "narwhal" only in comments, in ~1.5% of tickets;
//   - a "search…" word (searching, searched, search) in ~6% and a
//     "connect…" word (connection, connections, connected, connecting) in
//     ~12%, for the mid-word and finished-word prefix cases. These come from
//     their own random source, so the text above is the same as without
//     them.
func newSearchBench(b *testing.B) *bench {
	b.Helper()
	bn := newEmptyBench(b)
	g := newTextGen()
	extra := rand.New(rand.NewPCG(44, 1))
	extraWords := []struct {
		w string
		p float64
	}{
		{"searching", 0.02}, {"searched", 0.02}, {"search", 0.02},
		{"connection", 0.03}, {"connections", 0.03}, {"connected", 0.03}, {"connecting", 0.03},
	}
	// put inserts w at a position drawn from extra, not g.
	put := func(ws []string, w string) []string {
		i := extra.IntN(len(ws) + 1)
		return append(ws[:i], append([]string{w}, ws[i:]...)...)
	}
	expir := []string{"expiry", "expired", "expires"}
	ser := []string{"server", "service", "serializer"}
	join := func(ws []string) string { return strings.Join(ws, " ") }
	for start := 0; start < searchTickets; start += seedChunk {
		bn.write(b, func(tx *engine.Tx) (any, error) {
			for i := start; i < start+seedChunk; i++ {
				title := g.words(3 + g.r.IntN(4))
				title = g.maybe(title, 0.10, "session")
				title = g.maybe(title, 0.08, expir...)
				title = g.maybe(title, 0.15, ser...)
				body := g.words(20 + g.r.IntN(21))
				body = g.maybe(body, 0.05, "session")
				body = g.maybe(body, 0.05, expir...)
				body = g.maybe(body, 0.10, ser...)
				// Where each extra word goes: 0 title, 1 body, 2+ a comment.
				where := map[int][]string{}
				for _, x := range extraWords {
					if extra.Float64() < x.p {
						k := extra.IntN(2 + searchComments)
						where[k] = append(where[k], x.w)
					}
				}
				for _, w := range where[0] {
					title = put(title, w)
				}
				for _, w := range where[1] {
					body = put(body, w)
				}
				p := i % 4
				r, err := tx.Create(&engine.CreateInput{Title: join(title), Body: join(body), Priority: &p})
				if err != nil {
					return nil, err
				}
				n, err := tx.Resolve(r.ID)
				if err != nil {
					return nil, err
				}
				comments := make([][]string, searchComments)
				for c := range comments {
					comments[c] = g.words(25 + g.r.IntN(36))
				}
				pick := func() int { return g.r.IntN(searchComments) }
				if g.r.Float64() < 0.20 {
					c := pick()
					comments[c] = g.plant(comments[c], "session")
				}
				if g.r.Float64() < 0.20 {
					c := pick()
					comments[c] = g.plant(comments[c], expir[g.r.IntN(len(expir))])
				}
				if g.r.Float64() < 0.25 {
					c := pick()
					comments[c] = g.plant(comments[c], ser[g.r.IntN(len(ser))])
				}
				if g.r.Float64() < 0.015 {
					c := pick()
					comments[c] = g.plant(comments[c], "narwhal")
				}
				for c := range comments {
					for _, w := range where[2+c] {
						comments[c] = put(comments[c], w)
					}
				}
				for _, c := range comments {
					if _, err := tx.Comment(n, join(c)); err != nil {
						return nil, err
					}
				}
			}
			return nil, nil
		})
	}
	return bn
}

// BenchmarkSearch runs full-text queries (`q=`, as agents and the web
// search box send them) on 20k tickets with 60k comments. hits is the
// match count, so a comparison also shows both sides found the same. The
// size case reports the database's live bytes and the full-text index's
// share of them.
func BenchmarkSearch(b *testing.B) {
	bn := newSearchBench(b)
	ctx := context.Background()
	b.Run("size", func(b *testing.B) {
		db, fts := searchBenchSize(b, bn)
		for range b.N {
		}
		b.ReportMetric(float64(db), "db-bytes")
		b.ReportMetric(float64(fts), "fts-bytes")
	})
	for _, c := range []struct {
		name, q string
		// ui sends what the web search box does: every word as a prefix,
		// match=all and order=n (it filters the board; order is the
		// board's). The rest are agent-shaped: whole words, defaults.
		ui      bool
		mayMiss bool // finds nothing while prefixes stop at the stem (T-44)
	}{
		{name: "two-word-prefix", q: "sess* expi*", ui: true},
		{name: "broad-prefix", q: "ser*", ui: true},
		{name: "comment-only", q: "narwhal"},
		{name: "mixed", q: "session expi*", ui: true}, // a whole word and a prefix
		{name: "rare-plus-broad", q: "narwhal ser*", ui: true},
		{name: "mid-word-prefix", q: "searchi*", ui: true, mayMiss: true}, // past the stem "search"
		{name: "finished-word-prefix", q: "connections*", ui: true},       // must still find "connected"
		{name: "agent-words", q: "session expired server"},
		{name: "agent-broad-word", q: "session"},
		// Not every word matches together: zero hits, or (T-71) the
		// tickets matching any of them, best first.
		{name: "agent-no-full-match", q: "narwhal searching connected qtevalabsent", mayMiss: true},
		// A few tickets have both words; the best partial matches follow
		// them (T-131).
		{name: "agent-few-full-match", q: "narwhal searching"},
	} {
		b.Run(c.name, func(b *testing.B) {
			v := url.Values{"q": {c.q}}
			if c.ui {
				v.Set("order", "n")
				v.Set("match", "all")
			}
			q, err := api.ParseQuery(v)
			if err != nil {
				b.Fatal(err)
			}
			var hits uint64
			timed(b, func(int) {
				res, err := bn.svc.Query(ctx, bn.a, q)
				if err != nil {
					b.Fatal(err)
				}
				hits = res.Total
			})
			if hits == 0 && !c.mayMiss {
				b.Fatalf("%q matched nothing", c.q)
			}
			b.ReportMetric(float64(hits), "hits")
		})
	}
}

// searchBenchSize returns the workspace database's live bytes (pages in
// use, after a WAL truncate) and the bytes the full-text tables' shadow
// tables hold (FTS5 blocks, segment index terms and doc sizes).
func searchBenchSize(b *testing.B, bn *bench) (dbBytes, ftsBytes int64) {
	b.Helper()
	ctx := context.Background()
	h, err := bn.reg.Get(ctx, bn.ws)
	if err != nil {
		b.Fatal(err)
	}
	if err := h.DB.Checkpoint(); err != nil {
		b.Fatal(err)
	}
	db, err := sql.Open("sqlite3", "file:"+h.DB.Path()+"?mode=ro")
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	var pages, free, size int64
	if err := db.QueryRow(`SELECT (SELECT page_count FROM pragma_page_count), (SELECT freelist_count FROM pragma_freelist_count), (SELECT page_size FROM pragma_page_size)`).Scan(&pages, &free, &size); err != nil {
		b.Fatal(err)
	}
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND sql LIKE 'CREATE VIRTUAL TABLE % USING fts5(%'`)
	if err != nil {
		b.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			b.Fatal(err)
		}
		tables = append(tables, name)
	}
	rows.Close()
	for _, t := range tables {
		var n int64
		q := fmt.Sprintf(`SELECT (SELECT coalesce(sum(length(block)), 0) FROM "%[1]s_data")
			+ (SELECT coalesce(sum(length(term) + 16), 0) FROM "%[1]s_idx")`, t)
		if err := db.QueryRow(q).Scan(&n); err != nil {
			b.Fatal(err)
		}
		ftsBytes += n
		var docsize int
		if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = ?`, t+"_docsize").Scan(&docsize); err != nil {
			b.Fatal(err)
		}
		if docsize > 0 {
			if err := db.QueryRow(fmt.Sprintf(`SELECT coalesce(sum(length(sz) + 8), 0) FROM "%s_docsize"`, t)).Scan(&n); err != nil {
				b.Fatal(err)
			}
			ftsBytes += n
		}
	}
	return (pages - free) * size, ftsBytes
}

// BenchmarkCommentAdd adds a ~2 KB comment to a ticket that already has
// 50 comments of ~2 KB (a long implementation record) and to one with
// none. Each added comment is deleted again, untimed, so the thread stays
// at 50 for every iteration.
//
// Back-to-back writes never leave the store's checkpoint loop the idle
// second it waits for before truncating the WAL, so here the WAL would grow
// by ~140 KB per iteration (gigabytes over a run, past the tmpfs quota).
// The untimed step also truncates it every walEvery iterations: in
// production checkpoints run in the background, outside request latency.
func BenchmarkCommentAdd(b *testing.B) {
	bn := newBench(b)
	g := newTextGen()
	twoKB := func() string {
		var sb strings.Builder
		for sb.Len() < 2048 {
			sb.WriteString(g.vocab[g.zipf.Uint64()])
			sb.WriteByte(' ')
		}
		return sb.String()
	}
	const long, plain = 1, 2 // T-1 gets the thread; T-2 stays without comments
	bn.write(b, func(tx *engine.Tx) (any, error) {
		for range 50 {
			if _, err := tx.Comment(long, twoKB()); err != nil {
				return nil, err
			}
		}
		return nil, nil
	})
	ctx := context.Background()
	h, err := bn.reg.Get(ctx, bn.ws)
	if err != nil {
		b.Fatal(err)
	}
	const walEvery = 256
	for _, c := range []struct {
		name string
		n    uint32
	}{{"50x2KB", long}, {"plain", plain}} {
		b.Run(c.name, func(b *testing.B) {
			bodies := make([]string, 64)
			for i := range bodies {
				bodies[i] = twoKB()
			}
			var id uint64
			timedAfter(b, func(i int) {
				r, err := bn.svc.Write(ctx, bn.a, model.ScopeWrite, "", func(tx *engine.Tx) (any, error) {
					return tx.Comment(c.n, bodies[i%len(bodies)])
				})
				if err != nil {
					b.Fatal(err)
				}
				id = r.Value.(*engine.CommentResult).Comment
			}, func(i int) {
				if _, err := bn.svc.Write(ctx, bn.a, model.ScopeWrite, "", func(tx *engine.Tx) (any, error) {
					return tx.DeleteComment(c.n, id)
				}); err != nil {
					b.Fatal(err)
				}
				if i%walEvery == walEvery-1 {
					if err := h.DB.Checkpoint(); err != nil {
						b.Fatal(err)
					}
				}
			})
		})
	}
}
