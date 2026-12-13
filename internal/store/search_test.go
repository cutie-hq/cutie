package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/model"
)

// searchFixture is a workspace with one ticket per title, the n of each.
func searchFixture(t *testing.T, titles ...string) (*DB, *engine.Tenant, []uint32) {
	t.Helper()
	db, tn := open(t, filepath.Join(t.TempDir(), "w.db"))
	t.Cleanup(func() { tn.Close(); db.Close() })
	project(t, tn, "T", "Main")
	var ns []uint32
	for _, title := range titles {
		r := do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Create(&engine.CreateInput{Title: title}) })
		ns = append(ns, num(r.Value.(*engine.WriteResult).ID))
	}
	return db, tn, ns
}

func searchHits(t *testing.T, db *DB, q string) []uint32 {
	t.Helper()
	hits, err := db.Search(context.Background(), q)
	if err != nil {
		t.Fatalf("search %q: %v", q, err)
	}
	return hits.ToArray()
}

// A half-typed word that runs past its stem finds its tickets (T-44): a
// prefix also matches the stems of the workspace's words that start with it.
// Finished words and whole words match as before.
func TestSearchPrefixPastStem(t *testing.T) {
	db, tn, ns := searchFixture(t,
		"searching the tickets for connections", // 1
		"a search for connected things",         // 2
		"the sea is wet",                        // 3
		"session expired",                       // 4
		"running happily",                       // 5
		"using the contact form",                // 6
	)
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Comment(ns[3], "the connection reset", "") })
	for q, want := range map[string][]uint32{
		// Past the stem: searching → search, connection → connect,
		// running → run. "searchi" also finds "search" (2), the stem family
		// the finished word "searching" finds.
		"searchi*":   {1, 2},
		"searching":  {1, 2},
		"connectio*": {1, 2, 4},
		"runni*":     {5},
		// Inside the stem, and finished words: as before.
		"sear*":        {1, 2},
		"connections*": {1, 2, 4},
		"connections":  {1, 2, 4},
		"conta*":       {6},
		"sess* expi*":  {4},
		"sea":          {3},
		// Whole words are never expanded: "searchi" is not a word here.
		"searchi": nil,
		// Mixed, either order.
		"session connectio*": {4},
		"connectio* session": {4},
		// "using" stems to "us": a 2-letter prefix (not expanded) is still
		// inside the stem, and from 3 letters on it is expanded.
		"us*":  {6},
		"usi*": {6},
	} {
		if got := searchHits(t, db, q); !slices.Equal(got, want) {
			t.Errorf("search %q = %v, want %v", q, got, want)
		}
	}
	ftsIntact(t, db)
}

// Over expandMax words starting with a prefix, it matches stems only, as
// before. A deleted comment's words leave the vocabulary, so expansion
// comes back.
func TestSearchPrefixExpandCap(t *testing.T) {
	db, tn, ns := searchFixture(t, "running late", "word list")
	words := make([]string, expandMax) // with "running": expandMax+1 words start with "runni"
	for i := range words {
		words[i] = fmt.Sprintf("runnix%d", i)
	}
	r := do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Comment(ns[1], strings.Join(words, " "), "") })
	if got := searchHits(t, db, "runni*"); !slices.Equal(got, []uint32{ns[1]}) {
		t.Fatalf("over the cap: runni* = %v, want only the stem-prefix match %v", got, ns[1])
	}
	ftsIntact(t, db)
	do(t, tn, "", func(tx *engine.Tx) (any, error) {
		return tx.DeleteComment(ns[1], r.Value.(*engine.CommentResult).Comment)
	})
	if got, err := db.wordsWithPrefix(context.Background(), "runnix"); err != nil || len(got) != 0 {
		t.Fatalf("deleted comment's words still listed: %v %v", got, err)
	}
	if got := searchHits(t, db, "runni*"); !slices.Equal(got, []uint32{ns[0]}) {
		t.Fatalf("after delete: runni* = %v, want %v", got, ns[0])
	}
	ftsIntact(t, db)
}

// Which prefix terms are expanded: plain ASCII of at least expandMin, past
// the stem of a word the workspace has.
func TestExpandPrefixes(t *testing.T) {
	db, _, _ := searchFixture(t, "searching running", "naïveté connecting", "foo-bar")
	for _, c := range []struct{ term, want string }{
		{`"searchi"*`, `("searchi"* OR "searching")`},
		{`"SearchI"*`, `("SearchI"* OR "searching")`}, // folded like unicode61
		{`"sear"*`, `"sear"*`},                        // inside the stem
		{`"searchi"`, `"searchi"`},                    // a whole word
		{`"ru"*`, `"ru"*`},                            // under expandMin
		{`"naïv"*`, `"naïv"*`},                        // non-ASCII
		{`"foo-ba"*`, `"foo-ba"*`},                    // two tokens: a phrase
		{`"zebr"*`, `"zebr"*`},                        // no word starts with it
	} {
		got, err := db.expandPrefixes(context.Background(), []string{c.term})
		if err != nil || got[0] != c.want {
			t.Errorf("expand %s = %v %v, want %s", c.term, got, err, c.want)
		}
	}
}

// stem agrees with FTS5's porter, including stems that aren't a prefix of
// the word, and the pool serves concurrent searches.
func TestStem(t *testing.T) {
	got, err := stem(context.Background(), []string{"running", "searching", "connections", "agreed", "happy", "searchi"})
	if want := []string{"run", "search", "connect", "agre", "happi", "searchi"}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("stem = %v %v, want %v", got, err, want)
	}
	db, _, _ := searchFixture(t, "searching the tickets for connections")
	var wg sync.WaitGroup
	for range 4 * stemPool {
		wg.Go(func() {
			for range 20 {
				if hits, err := db.Search(context.Background(), "searchi* connectio*"); err != nil || hits.GetCardinality() != 1 {
					t.Errorf("concurrent search: %v %v", hits.ToArray(), err)
					return
				}
			}
		})
	}
	wg.Wait()
}

// Migration 0007 indexes the words a schema-6 workspace already has.
func TestSearchWordsBackfill(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.db")
	db, tn := open(t, path)
	project(t, tn, "T", "Main")
	r := do(t, tn, "", func(tx *engine.Tx) (any, error) {
		return tx.Create(&engine.CreateInput{Title: "connection pool", Body: "searching for leaks"})
	})
	n := num(r.Value.(*engine.WriteResult).ID)
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Comment(n, "running out of handles", "") })
	tn.Close()
	dropSearchWords(t, db)
	db.Close()

	db, tn = open(t, path)
	defer db.Close()
	defer tn.Close()
	for _, q := range []string{"connectio*", "searchi*", "runni*"} {
		if got := searchHits(t, db, q); !slices.Equal(got, []uint32{n}) {
			t.Fatalf("backfilled search %q = %v, want [%d]", q, got, n)
		}
	}
	ftsIntact(t, db)
}

// A search no ticket matches in full falls back to the tickets matching any
// of its words (T-71), leaving out words too common to tell tickets apart
// but never a prefix or phrase that matches; MatchAll never falls back,
// MatchAny always matches any word.
func TestSearchFallback(t *testing.T) {
	titles := []string{"lease expiry heap", "websocket reconnect"}
	for i := range 15 {
		titles = append(titles, fmt.Sprintf("filler %d", i)) // filler: 15 of 32 tickets
	}
	for i := range 15 {
		titles = append(titles, fmt.Sprintf("padding %d", i)) // padding: 15 of 32
	}
	titles = append(titles, "the connections pool", "searching the index")
	db, _, ns := searchFixture(t, titles...)
	db.fallbackFloor = 0 // 34 tickets: drop words in more than 3 of them
	lease, ws, filler, conn, searching := ns[0], ns[1], ns[2:17], ns[32], ns[33]
	ctx := context.Background()
	for _, c := range []struct {
		q     string
		match string
		want  []uint32
		any   bool
	}{
		{"lease expiry", MatchAuto, []uint32{lease}, false},          // every word: no fallback
		{"lease reconnect", MatchAuto, []uint32{lease, ws}, true},    // no ticket has both
		{"lease reconnect", MatchAll, nil, false},                    // the web box: never any word
		{"lease expiry", MatchAny, []uint32{lease}, true},            // any word, even when all match
		{"qtnowhere", MatchAuto, nil, false},                         // one word: nothing to fall back to
		{"filler lease qtnowhere", MatchAuto, []uint32{lease}, true}, // filler is too common to add
		{"filler padding", MatchAuto, filler, true},                  // all common: the rarest stays
		// A prefix counts by its stem, as FTS5 matches it ("connect"), and
		// one past its stem keeps the words it expands to.
		{"lease connection*", MatchAuto, []uint32{lease, conn}, true},
		{"lease searchi*", MatchAuto, []uint32{lease, searching}, true},
		// A phrase has no count: kept alone if it matches, else the rarest.
		{"filler lease-expiry", MatchAuto, []uint32{lease}, true},
		{"filler padding no-where", MatchAuto, filler, true},
	} {
		r, err := db.SearchWith(ctx, c.q, SearchOpts{Match: c.match, Rank: true})
		if err != nil {
			t.Fatalf("%q %s: %v", c.q, c.match, err)
		}
		got := r.Hits.ToArray()
		if !slices.Equal(got, c.want) && !(len(got) == 0 && len(c.want) == 0) || r.Any != c.any {
			t.Fatalf("%q %s = %v any=%v, want %v any=%v", c.q, c.match, got, r.Any, c.want, c.any)
		}
		if len(r.Ranked) != len(got) {
			t.Fatalf("%q: ranked %v, hits %v", c.q, r.Ranked, got)
		}
	}
}

// Ranked hits come best first: a word in the title outweighs the same word
// in a long body, and a ticket with more of the words outranks one with fewer.
func TestSearchRanked(t *testing.T) {
	db, tn := open(t, filepath.Join(t.TempDir(), "w.db"))
	t.Cleanup(func() { tn.Close(); db.Close() })
	project(t, tn, "T", "Main")
	create := func(title, body string) uint32 {
		r := do(t, tn, "", func(tx *engine.Tx) (any, error) {
			return tx.Create(&engine.CreateInput{Title: title, Body: body})
		})
		return num(r.Value.(*engine.WriteResult).ID)
	}
	inBody := create("unrelated", strings.Repeat("words about other things ", 20)+"quokka")
	inTitle := create("quokka habitat", "")
	both := create("quokka migration", "the wombat moved too")
	ctx := context.Background()
	r, err := db.SearchWith(ctx, "quokka", SearchOpts{Rank: true})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Ranked, []uint32{inTitle, both, inBody}) && !slices.Equal(r.Ranked, []uint32{both, inTitle, inBody}) {
		t.Fatalf("quokka ranked %v, want the title matches (%d, %d) before the body match %d", r.Ranked, inTitle, both, inBody)
	}
	r, err = db.SearchWith(ctx, "quokka wombat qtnowhere", SearchOpts{Rank: true})
	if err != nil || !r.Any || len(r.Ranked) != 3 || r.Ranked[0] != both {
		t.Fatalf("quokka wombat ranked %v any=%v (%v), want %d first", r.Ranked, r.Any, err, both)
	}
}

// A ranked search that few tickets match in full appends its best partial
// matches below them (T-131). Modelled on T-26, which "show who is building
// what" missed: common words gave it every-word hits elsewhere, and T-26
// says "working", not "building".
func TestSearchAppendsPartials(t *testing.T) {
	titles := []string{
		"Board: make leases visible (who's working on what)",
		"People on tickets: show who is building what, with display names",
		"Show who is building what in the agent sidebar",
		"Activity: what is building now, who started it, show it",
	}
	for i := range 12 {
		titles = append(titles, fmt.Sprintf("show the label picker %d", i))
		titles = append(titles, fmt.Sprintf("building the release %d", i))
	}
	db, _, ns := searchFixture(t, titles...)
	t26, full := ns[0], ns[1:4]
	ctx := context.Background()
	for _, q := range []string{"show who is building what", "who building what"} {
		r, err := db.SearchWith(ctx, q, SearchOpts{Rank: true})
		if err != nil {
			t.Fatal(err)
		}
		lead := slices.Sorted(slices.Values(r.Ranked[:min(3, len(r.Ranked))]))
		if !r.Any || r.Full == nil || !slices.Equal(r.Full.ToArray(), full) || !slices.Equal(lead, full) {
			t.Fatalf("%q: ranked %v any=%v full=%v, want %v first", q, r.Ranked, r.Any, r.Full, full)
		}
		// 24 tickets have some of the words: the best 10 follow, T-26 first.
		if len(r.Ranked) != 3+partialMax || r.Ranked[3] != t26 || r.Hits.GetCardinality() != uint64(len(r.Ranked)) {
			t.Fatalf("%q: ranked %v, want %d partial matches led by T-26 (%d)", q, r.Ranked, partialMax, t26)
		}
		// Unranked, or every word only: the every-word hits alone.
		for _, o := range []SearchOpts{{}, {Match: MatchAll, Rank: true}} {
			r, err := db.SearchWith(ctx, q, o)
			if err != nil || r.Any || r.Full != nil || !slices.Equal(r.Hits.ToArray(), full) {
				t.Fatalf("%q %+v: %v any=%v full=%v (%v), want %v", q, o, r.Hits, r.Any, r.Full, err, full)
			}
		}
	}
}

// From partialBelow every-word hits on, nothing is appended.
func TestSearchPartialsOnlyBelowAPage(t *testing.T) {
	var titles []string
	for i := range partialBelow - 1 {
		titles = append(titles, fmt.Sprintf("quokka wombat %d", i))
	}
	titles = append(titles, "quokka habitat")
	db, tn, _ := searchFixture(t, titles...)
	ctx := context.Background()
	r, err := db.SearchWith(ctx, "quokka wombat", SearchOpts{Rank: true})
	if err != nil || !r.Any || len(r.Ranked) != partialBelow {
		t.Fatalf("%d every-word hits: ranked %d any=%v (%v), want the partial match appended", partialBelow-1, len(r.Ranked), r.Any, err)
	}
	do(t, tn, "", func(tx *engine.Tx) (any, error) { return tx.Create(&engine.CreateInput{Title: "quokka wombat again"}) })
	r, err = db.SearchWith(ctx, "quokka wombat", SearchOpts{Rank: true})
	if err != nil || r.Any || r.Full != nil || len(r.Ranked) != partialBelow {
		t.Fatalf("%d every-word hits: ranked %d any=%v (%v), want them alone", partialBelow, len(r.Ranked), r.Any, err)
	}
}

// Search text is capped at SearchMaxWords words and SearchMaxBytes bytes
// (T-211): past them the search is refused as invalid before any SQL runs.
// Thousands of words used to fail inside SQLite and surface as internal.
func TestSearchTextCap(t *testing.T) {
	db, _, ns := searchFixture(t, "lease expiry heap")
	ctx := context.Background()
	words := func(n int) string {
		w := make([]string, n)
		for i := range w {
			w[i] = fmt.Sprintf("w%d", i)
		}
		return strings.Join(w, " ")
	}
	// At the cap: searched (no ticket has every word, so the any-word
	// fallback runs; it finds nothing).
	if r, err := db.SearchWith(ctx, words(SearchMaxWords), SearchOpts{Rank: true}); err != nil || r.Hits.GetCardinality() != 0 {
		t.Fatalf("%d words: %v", SearchMaxWords, err)
	}
	// Punctuation-only tokens aren't searched, so they don't count.
	q := "lease " + strings.Repeat("- ", SearchMaxWords)
	if got := searchHits(t, db, q); !slices.Equal(got, ns) {
		t.Fatalf("lease plus %d dashes = %v, want %v", SearchMaxWords, got, ns)
	}
	for _, q := range []string{
		words(SearchMaxWords + 1),
		// One term, but a phrase of every word: 1,023 of them took 2 s.
		strings.TrimSuffix(strings.Repeat("a-", SearchMaxWords+1), "-"),
		strings.Repeat("a", SearchMaxBytes+1),
		words(20000), // the pentest's shape
	} {
		_, err := db.SearchWith(ctx, q, SearchOpts{Rank: true})
		var me *model.Error
		if !errors.As(err, &me) || me.Code != model.CodeInvalid || me.Hint == "" {
			t.Fatalf("%d bytes: %v, want invalid with a hint", len(q), err)
		}
	}
}
