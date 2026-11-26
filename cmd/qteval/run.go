package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/brendanstennett/quick-ticket/internal/client"
)

// evalCase is one recollection of a target ticket and the queries a blind
// writer would send for it: a first search and two fallbacks.
type evalCase struct {
	ID           string   `json:"id"`
	Target       string   `json:"target"` // corpus key
	Kind         string   `json:"kind"`   // gist | detail | request
	Recollection string   `json:"recollection"`
	Queries      []string `json:"queries"`
}

// suite is one writer's cases (eval/search/cases-<writer>.json).
type suite struct {
	writer string
	cases  []evalCase
}

func readCases(data string) ([]suite, error) {
	files, err := filepath.Glob(filepath.Join(data, "cases-*.json"))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no cases-*.json in %s", data)
	}
	sort.Strings(files)
	var out []suite
	for _, f := range files {
		s := suite{writer: strings.TrimSuffix(strings.TrimPrefix(filepath.Base(f), "cases-"), ".json")}
		if err := readJSON(f, &s.cases); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

// result is one query's outcome. Modes:
//   - agent: the text as MCP and `qt ls -q` send it, default page of 50 in
//     the default order;
//   - ui: the search box's final text (word* on every word);
//   - ui-type: the first query typed one character at a time.
type result struct {
	Writer  string `json:"writer"`
	Mode    string `json:"mode"`
	Case    string `json:"case"`
	Kind    string `json:"kind"`
	Attempt int    `json:"attempt"`
	Q       string `json:"q"`
	Err     string `json:"err,omitempty"`
	Total   int    `json:"total"`
	// Rank is the target's 1-based position in the full result list in the
	// server's order; 0 when it isn't a hit. Page1 is Rank in 1..50.
	Rank  int  `json:"rank"`
	Page1 bool `json:"page1"`
	// What-ifs from the index for the same text (agent mode): BM25 order
	// (title x5) over the AND hits, and BM25 over the words ORed.
	// AndHits is how many tickets have every word (from the index).
	RankBM25  int     `json:"rank_bm25,omitempty"`
	RankOR    int     `json:"rank_or,omitempty"`
	AndHits   int     `json:"and_hits"`
	Fallback  bool    `json:"fallback,omitempty"` // the server answered match: any, no ticket having every word
	Partial   bool    `json:"partial,omitempty"`  // match: any below every_word hits (T-131)
	LatMs     float64 `json:"lat_ms,omitempty"`
	RespBytes int     `json:"resp_bytes,omitempty"`
	// ui-type: keystrokes until the target is among <= 20 hits (0 = never),
	// distinct box states, and how many of them showed nothing.
	Keystrokes int `json:"keystrokes,omitempty"`
	Typed      int `json:"typed,omitempty"`
	States     int `json:"states,omitempty"`
	Empty      int `json:"empty,omitempty"`
}

const (
	pageSize  = 50 // the default page an agent reads
	uiVisible = 20 // "found" in the box: the target among this many hits
)

type page struct {
	Items []struct {
		ID string `json:"id"`
	} `json:"items"`
	Total      int    `json:"total"`
	NextCursor string `json:"next_cursor"`
}

func errCode(err error) string {
	var e *client.Error
	if errors.As(err, &e) {
		return e.API.Code
	}
	return err.Error()
}

// allHits returns every hit's id in the server's order.
func allHits(c *client.Client, q string, extra url.Values) ([]string, int, error) {
	var ids []string
	cursor := ""
	for {
		v := url.Values{"q": {q}, "fields": {"id"}, "limit": {"500"}}
		for k, x := range extra {
			v[k] = x
		}
		if cursor != "" {
			v.Set("cursor", cursor)
		}
		var p page
		if err := c.Do(context.Background(), "GET", "/v1/tickets?"+v.Encode(), nil, &p); err != nil {
			return nil, 0, err
		}
		for _, it := range p.Items {
			ids = append(ids, it.ID)
		}
		if p.NextCursor == "" {
			return ids, p.Total, nil
		}
		cursor = p.NextCursor
	}
}

// uiParams are the parameters web/src/lib/backend/http.ts search() sends
// besides q: every word must match, in the board's order.
var uiParams = url.Values{"match": {"all"}, "order": {"n"}}

// uiQuery is the q that web/src/lib/backend/http.ts search() sends: word* on
// every word.
func uiQuery(text string) string {
	ws := strings.Fields(text)
	for i, w := range ws {
		if !strings.HasSuffix(w, "*") {
			ws[i] = w + "*"
		}
	}
	return strings.Join(ws, " ")
}

func rankOf(ids []string, id string) int {
	for i, x := range ids {
		if x == id {
			return i + 1
		}
	}
	return 0
}

func replay(c *client.Client, wi *whatIf, keys map[string]string, s suite) ([]result, error) {
	var out []result
	for _, cs := range s.cases {
		target, ok := keys[cs.Target]
		if !ok {
			return nil, fmt.Errorf("case %s: unknown target %s", cs.ID, cs.Target)
		}
		for ai, q := range cs.Queries {
			base := result{Writer: s.writer, Case: cs.ID, Kind: cs.Kind, Attempt: ai + 1, Q: q}

			// The agent's call exactly: default limit and fields.
			r := base
			r.Mode = "agent"
			var raw json.RawMessage
			t0 := time.Now()
			err := c.Do(context.Background(), "GET", "/v1/tickets?"+url.Values{"q": {q}}.Encode(), nil, &raw)
			r.LatMs = float64(time.Since(t0).Microseconds()) / 1000
			r.RespBytes = len(raw)
			if err != nil {
				r.Err = errCode(err)
			} else {
				var first struct {
					Match     string `json:"match"`
					EveryWord int    `json:"every_word"`
				}
				if err := json.Unmarshal(raw, &first); err != nil {
					return nil, err
				}
				r.Fallback = first.Match == "any" && first.EveryWord == 0
				r.Partial = first.Match == "any" && first.EveryWord > 0
				ids, total, err := allHits(c, q, nil)
				if err != nil {
					return nil, err
				}
				r.Total, r.Rank = total, rankOf(ids, target)
				r.Page1 = r.Rank >= 1 && r.Rank <= pageSize
			}
			// What-ifs from the index alone, whatever the server does.
			if r.AndHits, r.RankBM25, err = wi.rank(ftsMatch(q, "AND"), target); err != nil {
				return nil, err
			}
			if _, r.RankOR, err = wi.rank(ftsMatch(q, "OR"), target); err != nil {
				return nil, err
			}
			out = append(out, r)

			// The search box's final text.
			r = base
			r.Mode = "ui"
			r.Q = uiQuery(q)
			if ids, total, err := allHits(c, r.Q, uiParams); err != nil {
				r.Err = errCode(err)
			} else {
				r.Total, r.Rank = total, rankOf(ids, target)
				r.Page1 = r.Rank >= 1 && r.Rank <= pageSize
			}
			out = append(out, r)

			if ai == 0 {
				r, err := typing(c, base, q, target)
				if err != nil {
					return nil, err
				}
				out = append(out, r)
			}
		}
	}
	return out, nil
}

// typing types q into the search box one character at a time. Every distinct
// box text is a search (the box debounces, so a fast typist sends fewer).
func typing(c *client.Client, base result, q, target string) (result, error) {
	r := base
	r.Mode = "ui-type"
	rs := []rune(q)
	r.Typed = len(rs)
	last := ""
	for k := 1; k <= len(rs); k++ {
		s := uiQuery(string(rs[:k]))
		if s == "" || s == last {
			continue
		}
		last = s
		r.States++
		var p page
		v := url.Values{"q": {s}, "fields": {"id"}, "limit": {fmt.Sprint(uiVisible)}}
		for k, x := range uiParams {
			v[k] = x
		}
		if err := c.Do(context.Background(), "GET", "/v1/tickets?"+v.Encode(), nil, &p); err != nil {
			if errCode(err) == "too_broad" {
				continue
			}
			return r, err
		}
		if p.Total == 0 {
			r.Empty++
			continue
		}
		if r.Keystrokes == 0 && p.Total <= uiVisible {
			for _, it := range p.Items {
				if it.ID == target {
					r.Keystrokes, r.Total = k, p.Total
				}
			}
		}
	}
	return r, nil
}

// ftsMatch quotes each word as store.ftsTerms does, joined with op. Prefixes
// are left as plain FTS5 prefixes (no T-44 expansion); agents don't use
// them.
func ftsMatch(q, op string) string {
	var terms []string
	for _, f := range strings.Fields(q) {
		prefix := strings.HasSuffix(f, "*")
		f = strings.Trim(f, "*")
		if !strings.ContainsFunc(f, func(r rune) bool {
			return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.Is(unicode.Co, r)
		}) {
			continue
		}
		t := `"` + strings.ReplaceAll(f, `"`, `""`) + `"`
		if prefix {
			t += "*"
		}
		terms = append(terms, t)
	}
	return strings.Join(terms, " "+op+" ")
}

// whatIf ranks queries straight from the workspace's full-text index, to
// score search policies the server doesn't implement.
type whatIf struct {
	db   *sql.DB
	idOf map[int64]string
}

func openWhatIf(path string) (*whatIf, error) {
	db, err := sql.Open("sqlite3", "file:"+path+"?mode=ro")
	if err != nil {
		return nil, err
	}
	w := &whatIf{db: db, idOf: map[int64]string{}}
	rows, err := db.Query(`SELECT t.n, p.prefix || '-' || t.num FROM tickets t JOIN projects p ON p.id = t.project`)
	if err != nil {
		db.Close()
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var n int64
		var id string
		if err := rows.Scan(&n, &id); err != nil {
			db.Close()
			return nil, err
		}
		w.idOf[n] = id
	}
	return w, rows.Err()
}

func (w *whatIf) close() { w.db.Close() }

// rank returns how many tickets match and the target's 1-based BM25 rank
// among them (title weighted x5), or 0.
func (w *whatIf) rank(match, target string) (count, rank int, err error) {
	if match == "" {
		return 0, 0, nil
	}
	rows, err := w.db.Query(`SELECT rowid FROM tickets_fts WHERE tickets_fts MATCH ? ORDER BY bm25(tickets_fts, 5.0, 1.0, 1.0)`, match)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		count++
		var n int64
		if err := rows.Scan(&n); err != nil {
			return 0, 0, err
		}
		if rank == 0 && w.idOf[n] == target {
			rank = count
		}
	}
	return count, rank, rows.Err()
}
