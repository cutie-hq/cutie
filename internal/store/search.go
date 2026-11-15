package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"

	"github.com/mattn/go-sqlite3"
)

// Prefix expansion (T-44). tickets_fts holds porter stems and FTS5 stems a
// prefix query's text, so "searchi"* finds nothing: the index holds
// "search", which doesn't start with "searchi". expandPrefixes adds the
// workspace's words that start with the prefix to the term, as whole words
// that FTS5 stems like any other: ("searchi"* OR "searching") also finds
// tickets with "search" and "searched", the stem family the finished word
// finds. A word is added only when the stem prefix misses its stem, so a
// prefix still inside its stem ("sear", "connections") is left as it is.
const (
	// expandMin is the shortest prefix that is expanded. Shorter ones match
	// stems only, as before, which loses nothing in practice: porter leaves
	// at least two letters ("using" → "us"), so a 1–2 letter prefix of a
	// word is a prefix of its stem. It saves listing words on every early
	// keystroke.
	expandMin = 3
	// expandMax is the most words one prefix may start. A prefix with more
	// is short and common, rarely past a stem, and matches as before
	// rather than adding a long OR.
	expandMax = 64
	// stemPool is the number of private in-memory databases that stem
	// candidate words: at most this many searches stem at once, and others
	// wait for one. Stemming 65 words takes tens of microseconds.
	stemPool = 4
)

// expandPrefixes rewrites each expandable prefix term "p"* of ftsTerms'
// output as ("p"* OR "w1" OR …). A prefix that is shorter than expandMin,
// not plain ASCII letters and digits (non-ASCII would need unicode61's
// case and diacritic folding, and a multi-token prefix is a phrase), or
// starts more than expandMax words keeps today's stem-prefix match.
func (db *DB) expandPrefixes(ctx context.Context, terms []string) ([]string, error) {
	out := make([]string, len(terms))
	for i, t := range terms {
		out[i] = t
		p, ok := strings.CutSuffix(t, `"*`)
		if !ok {
			continue
		}
		p = strings.ToLower(p[1:])
		if len(p) < expandMin || strings.ContainsFunc(p, func(r rune) bool { return r >= 0x80 || !isTokenRune(r) }) {
			continue
		}
		words, err := db.wordsWithPrefix(ctx, p)
		if err != nil {
			return nil, err
		}
		if len(words) == 0 || len(words) > expandMax {
			continue
		}
		stems, err := stem(ctx, append([]string{p}, words...))
		if err != nil {
			return nil, err
		}
		var add []string
		seen := map[string]bool{}
		for j, w := range words {
			s := stems[j+1]
			if strings.HasPrefix(s, stems[0]) || seen[s] {
				continue
			}
			seen[s] = true
			add = append(add, `"`+strings.ReplaceAll(w, `"`, `""`)+`"`)
		}
		if len(add) > 0 {
			out[i] = "(" + t + " OR " + strings.Join(add, " OR ") + ")"
		}
	}
	return out, nil
}

// fallbackCommon: a word in more than 1/fallbackCommon of the tickets
// (and more than fallbackFloor) is left out of the any-word fallback.
// Measured on the T-70 eval (20k tickets): at a tenth, ranking loses nothing
// and the fallback's p99 drops from ~6 ms to ~2.5 ms; at a twentieth it
// loses 3–5 points. Below the floor, scoring a word's tickets is cheap, so a
// small workspace keeps every word.
const (
	fallbackCommon = 10
	fallbackFloor  = 1000
)

// dropCommon keeps the expanded terms (aligned with raw, ftsTerms' output)
// worth ORing: a word in no ticket adds nothing, and a word in more than
// max(1/fallbackCommon of the tickets, the floor) only adds cost. If every
// word that matches anything is that common, the rarest one stays. A word's
// ticket count is its stem's in tickets_fts_v. A prefix's is the sum over
// the stems that start with its own stem, which is what FTS5 matches
// ("connections"* matches connect…; an overcount, which is fine here). Some
// terms have no count and are kept: a prefix whose stem starts no stem but
// that expandPrefixes widened with the workspace's words ("searchi"* OR
// "searching"), a non-ASCII prefix, and a phrase (one quoted word the
// tokenizer splits, such as two-pass), which is specific already. If they
// are all that is kept, they must match something, or the rarest word stays
// instead.
func (db *DB) dropCommon(ctx context.Context, raw, terms []string) ([]string, error) {
	var tickets int64 // max(n): deleted tickets count too, fine for a threshold
	if err := db.r.QueryRowContext(ctx, `SELECT coalesce(max(n), 0) FROM tickets`).Scan(&tickets); err != nil {
		return nil, err
	}
	limit := max(tickets/fallbackCommon, db.fallbackFloor)
	count := make([]int64, len(raw)) // -1: no count, kept
	var words []string               // a word, or a prefix's text, to stem
	var at []int
	for i, t := range raw {
		inner, prefix := strings.CutSuffix(t, `"*`)
		if !prefix {
			inner = strings.TrimSuffix(inner, `"`)
		}
		inner = strings.ReplaceAll(strings.TrimPrefix(inner, `"`), `""`, `"`)
		tokens := strings.FieldsFunc(inner, func(r rune) bool { return !isTokenRune(r) })
		if len(tokens) != 1 || prefix && strings.ContainsFunc(tokens[0], func(r rune) bool { return r >= 0x80 }) {
			count[i] = -1
			continue
		}
		words = append(words, tokens[0])
		at = append(at, i)
	}
	if len(words) > 0 {
		stems, err := stem(ctx, words)
		if err != nil {
			return nil, err
		}
		for j, s := range stems {
			i := at[j]
			if !strings.HasSuffix(raw[i], "*") {
				err := db.r.QueryRowContext(ctx, `SELECT doc FROM tickets_fts_v WHERE term = ?`, s).Scan(&count[i])
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return nil, err
				}
				continue
			}
			if s != "" {
				hi := s[:len(s)-1] + string(s[len(s)-1]+1)
				if err := db.r.QueryRowContext(ctx, `SELECT coalesce(sum(doc), 0) FROM tickets_fts_v WHERE term >= ? AND term < ?`, s, hi).Scan(&count[i]); err != nil {
					return nil, err
				}
			}
			if count[i] == 0 && terms[i] != raw[i] {
				count[i] = -1 // matches the words expandPrefixes added
			}
		}
	}
	var keep []string
	counted := false // keep holds a term with a count
	rarest := -1
	for i, c := range count {
		if c == 0 {
			continue
		}
		if c < 0 || c <= limit {
			keep = append(keep, terms[i])
			counted = counted || c > 0
		}
		if c > 0 && (rarest < 0 || c < count[rarest]) {
			rarest = i
		}
	}
	if len(keep) > 0 && !counted && rarest >= 0 {
		// Only terms without a count are left, beside common words: if they
		// match nothing, fall back to the rarest word rather than to nothing.
		var one int
		err := db.r.QueryRowContext(ctx, `SELECT 1 FROM tickets_fts WHERE tickets_fts MATCH ? LIMIT 1`, strings.Join(keep, " OR ")).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			keep = nil
		} else if err != nil {
			return nil, err
		}
	}
	switch {
	case len(keep) > 0:
		return keep, nil
	case rarest >= 0:
		return []string{terms[rarest]}, nil
	default:
		return terms, nil // no word matches anything
	}
}

// wordsWithPrefix lists up to expandMax+1 words in the workspace that
// start with p (lower-case ASCII), in order.
func (db *DB) wordsWithPrefix(ctx context.Context, p string) ([]string, error) {
	hi := p[:len(p)-1] + string(p[len(p)-1]+1)
	rows, err := db.r.QueryContext(ctx, `SELECT term FROM search_words_v WHERE term >= ? AND term < ? LIMIT ?`, p, hi, expandMax+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var words []string
	for rows.Next() {
		var w string
		if err := rows.Scan(&w); err != nil {
			return nil, err
		}
		words = append(words, w)
	}
	return words, rows.Err()
}

// stemDB is the pool of private in-memory databases stem uses, one porter
// table each (created as each connection opens). Opened on first use and
// kept for the life of the process.
var stemDB = sync.OnceValues(func() (*sql.DB, error) {
	sql.Register("sqlite3_qt_stem", &sqlite3.SQLiteDriver{
		ConnectHook: func(c *sqlite3.SQLiteConn) error {
			_, err := c.Exec(`
				CREATE VIRTUAL TABLE stem USING fts5(w, content='', contentless_delete=1, tokenize='porter unicode61');
				CREATE VIRTUAL TABLE stem_v USING fts5vocab(stem, 'instance')`, nil)
			return err
		},
	})
	db, err := sql.Open("sqlite3_qt_stem", ":memory:")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(stemPool)
	db.SetMaxIdleConns(stemPool)
	return db, nil
})

// stem returns FTS5's porter stem of each word (one token each), in order:
// the same tokenizer as tickets_fts, so the stems agree with the index. It
// indexes the words in a private in-memory table, reads each one's term
// back, and rolls back.
func stem(ctx context.Context, words []string) ([]string, error) {
	db, err := stemDB()
	if err != nil {
		return nil, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var q strings.Builder
	args := make([]any, 0, 2*len(words))
	q.WriteString(`INSERT INTO stem(rowid, w) VALUES `)
	for i, w := range words {
		if i > 0 {
			q.WriteByte(',')
		}
		q.WriteString("(?,?)")
		args = append(args, i, w)
	}
	if _, err := tx.ExecContext(ctx, q.String(), args...); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT doc, term FROM stem_v`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, len(words))
	for rows.Next() {
		var i int
		var s string
		if err := rows.Scan(&i, &s); err != nil {
			return nil, err
		}
		out[i] = s
	}
	return out, rows.Err()
}
