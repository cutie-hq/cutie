package engine

import (
	"sort"
	"strconv"
	"strings"

	"github.com/RoaringBitmap/roaring/v2"

	"github.com/cutie-hq/cutie/internal/model"
)

// Query filters tickets. Every non-empty clause is ANDed; values within
// Statuses / Categories are ORed. Labels are ANDed; "key:*" matches any
// label with that key.
type Query struct {
	Project    string // prefix; "" = every project
	Statuses   []string
	Categories []string
	Labels     []string
	Assignee   string // comma list, any matches; "-" = unassigned
	Reporter   string
	Parent     string
	Ready      *bool
	Blocked    *bool
	Leased     *bool
	Within     *roaring.Bitmap // pre-filter (e.g. full-text matches)
	Ranked     []uint32        // Within, best first: what order "relevance" pages through
	Full       *roaring.Bitmap // the part of Within that matched every word, when it leads Ranked above partial matches
	Order      string          // "n" (default), "-n", "priority", "relevance"
	Cursor     string
	Limit      int
	Fields     Fields // from ParseFields; zero renders the id only
}

type QueryResult struct {
	Items      []View `json:"items"`
	Total      uint64 `json:"total"`
	NextCursor string `json:"next_cursor,omitempty"`
	// Match is "any" when some or all of the hits match only some words of
	// the text; omitted otherwise.
	Match string `json:"match,omitempty" enum:"any"`
	// EveryWord, with match any, is how many hits match every word: they
	// come first, and the rest match some. Omitted when none do.
	EveryWord uint64 `json:"every_word,omitempty"`
}

// ResolveMe rewrites each "me" in an assignee list (comma separated) to
// name, the caller's principal.
func ResolveMe(list, name string) string {
	if list == "" {
		return ""
	}
	parts := strings.Split(list, ",")
	for i, a := range parts {
		if a = strings.TrimSpace(a); a == "me" {
			a = name
		}
		parts[i] = a
	}
	return strings.Join(parts, ",")
}

// compile turns q's filter clauses into a fresh bitmap the caller may mutate.
func (s *State) compile(q *Query) (*roaring.Bitmap, error) {
	b := s.all.Clone()
	if q.Project != "" {
		p, err := s.lookupProject(q.Project)
		if err != nil {
			return nil, err
		}
		if x := s.byProject[p.ID]; x != nil {
			b.And(x)
		} else {
			return roaring.New(), nil
		}
	}
	if len(q.Statuses) > 0 {
		u := roaring.New()
		for _, name := range q.Statuses {
			st, err := s.lookupStatus(name)
			if err != nil {
				return nil, err
			}
			if x := s.byStatus[st.ID]; x != nil {
				u.Or(x)
			}
		}
		b.And(u)
	}
	if len(q.Categories) > 0 {
		u := roaring.New()
		for _, c := range q.Categories {
			cat, err := model.ParseCategory(c)
			if err != nil {
				return nil, err
			}
			u.Or(s.byCat[cat])
		}
		b.And(u)
	}
	for _, raw := range q.Labels {
		l := NormalizeLabel(raw)
		if k, ok := keyWildcard(l); ok {
			u := roaring.New()
			for _, id := range s.labelsByKey[k] {
				if x := s.byLabel[id]; x != nil {
					u.Or(x)
				}
			}
			b.And(u)
			continue
		}
		id, ok := s.labelByName[l]
		if !ok {
			return roaring.New(), nil
		}
		if x := s.byLabel[id]; x != nil {
			b.And(x)
		} else {
			return roaring.New(), nil
		}
	}
	if q.Assignee != "" {
		u := roaring.New()
		for _, a := range strings.Split(q.Assignee, ",") {
			switch a = strings.TrimSpace(a); a {
			case "":
				continue
			case "-":
				a = ""
			}
			if x := s.byAssignee[a]; x != nil {
				u.Or(x)
			}
		}
		b.And(u)
	}
	if q.Reporter != "" {
		if x := s.byReporter[q.Reporter]; x != nil {
			b.And(x)
		} else {
			return roaring.New(), nil
		}
	}
	if q.Parent != "" {
		p, err := s.Resolve(q.Parent)
		if isNotFound(err) {
			return roaring.New(), nil
		}
		if err != nil {
			return nil, err
		}
		b.And(roaring.BitmapOf(s.children[p]...))
	}
	applyBool(b, q.Ready, s.readySet())
	applyBool(b, q.Blocked, s.depsOpen)
	applyBool(b, q.Leased, s.leased)
	if q.Within != nil {
		b.And(q.Within)
	}
	return b, nil
}

func applyBool(b *roaring.Bitmap, want *bool, set *roaring.Bitmap) {
	if want == nil {
		return
	}
	if *want {
		b.And(set)
	} else {
		b.AndNot(set)
	}
}

const (
	DefaultLimit = 50
	MaxLimit     = 500
)

// Run executes q and renders a page of views. Caller holds RLock.
func (s *State) Run(q *Query) (*QueryResult, error) {
	b, err := s.compile(q)
	if err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultLimit
	}
	limit = min(limit, MaxLimit)
	// Zero is fields=id: ParseFields turns "" into DefaultFields.
	fields := q.Fields
	res := &QueryResult{Total: b.GetCardinality(), Items: []View{}}
	if q.Full != nil {
		res.EveryWord = b.AndCardinality(q.Full)
	}
	var page []uint32
	var next string
	switch q.Order {
	case "", "n":
		after, err := cursorN(q.Cursor)
		if err != nil {
			return nil, err
		}
		it := b.Iterator()
		it.AdvanceIfNeeded(after + 1)
		for it.HasNext() && len(page) <= limit {
			page = append(page, it.Next())
		}
		if len(page) > limit {
			page = page[:limit]
			next = strconv.FormatUint(uint64(page[limit-1]), 10)
		}
	case "-n":
		before, err := cursorN(q.Cursor)
		if err != nil {
			return nil, err
		}
		it := b.ReverseIterator()
		for it.HasNext() && len(page) <= limit {
			n := it.Next()
			if before != 0 && n >= before {
				continue
			}
			page = append(page, n)
		}
		if len(page) > limit {
			page = page[:limit]
			next = strconv.FormatUint(uint64(page[limit-1]), 10)
		}
	case "priority":
		// cursor = "p.n": resume at priority p after ticket n.
		cp, cn := 0, uint32(0)
		if q.Cursor != "" {
			ps, ns, ok := strings.Cut(q.Cursor, ".")
			pv, e1 := strconv.Atoi(ps)
			nv, e2 := strconv.ParseUint(ns, 10, 32)
			if !ok || e1 != nil || e2 != nil || pv < 0 || pv >= len(s.byPrio) {
				return nil, model.Invalid("bad cursor")
			}
			cp, cn = pv, uint32(nv)
		}
		for p := cp; p < len(s.byPrio) && len(page) <= limit; p++ {
			c := roaring.And(b, s.byPrio[p])
			it := c.Iterator()
			if p == cp {
				it.AdvanceIfNeeded(cn + 1)
			}
			for it.HasNext() && len(page) <= limit {
				page = append(page, it.Next())
			}
		}
		if len(page) > limit {
			page = page[:limit]
			p := int(s.tickets[page[limit-1]].Priority)
			next = strconv.Itoa(p) + "." + strconv.FormatUint(uint64(page[limit-1]), 10)
		}
	case "relevance":
		// cursor = the position in Ranked to resume at.
		if q.Ranked == nil {
			return nil, model.Invalid("order relevance needs a full-text search").WithHint("add q, or order by n, -n or priority")
		}
		i := 0
		if q.Cursor != "" {
			v, err := strconv.Atoi(q.Cursor)
			if err != nil || v < 0 {
				return nil, model.Invalid("bad cursor")
			}
			i = v
		}
		for ; i < len(q.Ranked) && len(page) <= limit; i++ {
			if b.Contains(q.Ranked[i]) {
				page = append(page, q.Ranked[i])
			}
		}
		if len(page) > limit {
			page = page[:limit]
			next = strconv.Itoa(i - 1) // the first one this page didn't take
		}
	default:
		return nil, model.Invalid("unknown order %q", q.Order).WithHint("n, -n, priority or relevance")
	}
	for _, n := range page {
		res.Items = append(res.Items, s.view(s.tickets[n], fields))
	}
	res.NextCursor = next
	return res, nil
}

func cursorN(c string) (uint32, error) {
	if c == "" {
		return 0, nil
	}
	v, err := strconv.ParseUint(c, 10, 32)
	if err != nil {
		return 0, model.Invalid("bad cursor")
	}
	return uint32(v), nil
}

// --- label suggestions ----------------------------------------------------

// suggestLabel returns the closest known label to l, or "" if none is close.
func (s *State) suggestLabel(l string) string {
	best, bestD := "", 1<<30
	for id := 1; id < len(s.labelNames); id++ {
		name := s.labelNames[id]
		d := osaDistance(l, name)
		// Prefer same-key labels; plural/singular is a common drift.
		if labelKey(name) != "" && labelKey(name) == labelKey(l) {
			d--
		}
		if d < bestD {
			best, bestD = name, d
		}
	}
	limit := max(2, len(l)/3)
	if bestD <= limit {
		return best
	}
	return ""
}

// osaDistance is the optimal-string-alignment (restricted Damerau-
// Levenshtein) edit distance.
func osaDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	la, lb := len(ra), len(rb)
	d := make([][]int, la+1)
	for i := range d {
		d[i] = make([]int, lb+1)
		d[i][0] = i
	}
	for j := 0; j <= lb; j++ {
		d[0][j] = j
	}
	for i := 1; i <= la; i++ {
		for j := 1; j <= lb; j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[la][lb]
}

func sortU32(xs []uint32)     { sort.Slice(xs, func(i, j int) bool { return xs[i] < xs[j] }) }
func sortStrings(xs []string) { sort.Strings(xs) }
