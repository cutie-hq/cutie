package main

import (
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
)

// summary is a run's outcome, and the shape of baseline.json. Metrics are
// counts out of a denominator ([count, of]) so two runs compare exactly;
// latency is reported but never compared as a regression.
type summary struct {
	Load    loadStats             `json:"load"`
	Writers map[string]*writerSum `json:"writers"`
	Latency map[string]float64    `json:"latency_ms"`
}

type writerSum struct {
	Metrics map[string][2]int `json:"metrics"`
	// Cases whose target the agent finds on page 1: with the first search,
	// and with any of the three.
	FoundFirst   []string `json:"found_first"`
	FoundWithin3 []string `json:"found_within_3"`
}

// metric names and labels, in report order. A trailing "*" is expanded per
// recollection kind.
var metricOrder = []struct{ key, label string }{
	{"agent.first", "First search finds it (page 1 of 50)"},
	{"agent.within3", "Within 3 searches"},
	{"agent.first.*", "  first search, %s"},
	{"agent.within3.*", "  within 3, %s"},
	{"agent.first_any", "First search: target anywhere in the hits"},
	{"agent.first_zero", "First search: zero hits"},
	{"agent.first_too_broad", "First search: too_broad"},
	{"agent.first_hits_p50", "First search: hits, median"},
	{"agent.first_bytes_p50", "First search: response bytes, median"},
	{"ui.final_visible", "Search box, final text: target among ≤20 hits"},
	{"ui.final_any", "Search box, final text: target in the hits"},
	{"ui.typing_visible", "Search box, typing: target among ≤20 hits at some keystroke"},
	{"ui.keystrokes_p50", "Search box, typing: keystrokes to find it, median"},
	{"ui.typing_blank_queries", "Search box, typing: queries that show an empty board at some point"},
	{"ui.typing_blank_states", "Search box, typing: box states with an empty board"},
	{"agent.first_fallback", "First search: fell back to any word (match: any)"},
	{"agent.first_partial", "First search: partial matches below every-word hits (every_word)"},
	{"whatif.today.first_top5", "First search: target in the top 5, in the server's order"},
	{"whatif.bm25.first_top5", "What-if, AND + BM25: first search top 5"},
	{"whatif.fallback.first_top1", "What-if, AND + BM25, OR when AND finds nothing: first search top 1"},
	{"whatif.fallback.first_top5", "What-if, AND + BM25, OR when AND finds nothing: first search top 5"},
	{"whatif.fallback.within3_top5", "What-if, AND + BM25, OR when AND finds nothing: within 3 top 5"},
	{"whatif.or.first_top5", "What-if, always OR + BM25: first search top 5"},
}

var kinds = []string{"gist", "detail", "request"}

// valueOnly marks metrics that are values, not counts out of a total.
func valueOnly(key string) bool { return strings.HasSuffix(key, "_p50") }

func summarize(st loadStats, suites []suite, rs []result) *summary {
	s := &summary{Load: st, Writers: map[string]*writerSum{}, Latency: map[string]float64{}}
	var lat, latAll, latAny, latPart []float64
	for _, su := range suites {
		w := &writerSum{Metrics: map[string][2]int{}}
		s.Writers[su.writer] = w
		agent := map[string][]result{} // case -> attempts in order
		ui := map[string]result{}      // case -> first query's final text
		typ := map[string]result{}
		kindOf := map[string]string{}
		for _, r := range rs {
			if r.Writer != su.writer {
				continue
			}
			kindOf[r.Case] = r.Kind
			switch r.Mode {
			case "agent":
				agent[r.Case] = append(agent[r.Case], r)
				lat = append(lat, r.LatMs)
				switch {
				case r.Fallback:
					latAny = append(latAny, r.LatMs)
				case r.Partial:
					latPart = append(latPart, r.LatMs)
				default:
					latAll = append(latAll, r.LatMs)
				}
			case "ui":
				if r.Attempt == 1 {
					ui[r.Case] = r
				}
			case "ui-type":
				typ[r.Case] = r
			}
		}
		count := func(key string, ok func(c string) bool, cases []string) {
			k := 0
			for _, c := range cases {
				if ok(c) {
					k++
				}
			}
			w.Metrics[key] = [2]int{k, len(cases)}
		}
		var all []string
		byKind := map[string][]string{}
		for _, c := range su.cases {
			all = append(all, c.ID)
			byKind[c.Kind] = append(byKind[c.Kind], c.ID)
		}
		first := func(c string) result { return agent[c][0] }
		within := func(c string, ok func(r result) bool) bool { return slices.ContainsFunc(agent[c], ok) }
		page1 := func(r result) bool { return r.Page1 }
		count("agent.first", func(c string) bool { return first(c).Page1 }, all)
		count("agent.within3", func(c string) bool { return within(c, page1) }, all)
		for _, k := range kinds {
			count("agent.first."+k, func(c string) bool { return first(c).Page1 }, byKind[k])
			count("agent.within3."+k, func(c string) bool { return within(c, page1) }, byKind[k])
		}
		count("agent.first_any", func(c string) bool { return first(c).Rank > 0 }, all)
		count("agent.first_zero", func(c string) bool { return first(c).Err == "" && first(c).Total == 0 }, all)
		count("agent.first_too_broad", func(c string) bool { return first(c).Err == "too_broad" }, all)
		count("agent.first_fallback", func(c string) bool { return first(c).Fallback }, all)
		count("agent.first_partial", func(c string) bool { return first(c).Partial }, all)
		var hits, bytes, keys []int
		for _, c := range all {
			if first(c).Err == "" {
				hits = append(hits, first(c).Total)
			}
			bytes = append(bytes, first(c).RespBytes)
			if typ[c].Keystrokes > 0 {
				keys = append(keys, typ[c].Keystrokes)
			}
		}
		w.Metrics["agent.first_hits_p50"] = [2]int{median(hits), 0}
		w.Metrics["agent.first_bytes_p50"] = [2]int{median(bytes), 0}

		count("ui.final_visible", func(c string) bool { return ui[c].Rank > 0 && ui[c].Total <= uiVisible }, all)
		count("ui.final_any", func(c string) bool { return ui[c].Rank > 0 }, all)
		count("ui.typing_visible", func(c string) bool { return typ[c].Keystrokes > 0 }, all)
		w.Metrics["ui.keystrokes_p50"] = [2]int{median(keys), 0}
		count("ui.typing_blank_queries", func(c string) bool { return typ[c].Empty > 0 }, all)
		states, empty := 0, 0
		for _, c := range all {
			states += typ[c].States
			empty += typ[c].Empty
		}
		w.Metrics["ui.typing_blank_states"] = [2]int{empty, states}

		top := func(k int, rank func(r result) int) func(r result) bool {
			return func(r result) bool { x := rank(r); return x > 0 && x <= k }
		}
		today := func(r result) int {
			if r.Err != "" {
				return 0
			}
			return r.Rank
		}
		bm25 := func(r result) int { return r.RankBM25 }
		fallback := func(r result) int {
			if r.AndHits == 0 {
				return r.RankOR
			}
			return r.RankBM25
		}
		or := func(r result) int { return r.RankOR }
		count("whatif.today.first_top5", func(c string) bool { return top(5, today)(first(c)) }, all)
		count("whatif.bm25.first_top5", func(c string) bool { return top(5, bm25)(first(c)) }, all)
		count("whatif.fallback.first_top1", func(c string) bool { return top(1, fallback)(first(c)) }, all)
		count("whatif.fallback.first_top5", func(c string) bool { return top(5, fallback)(first(c)) }, all)
		count("whatif.fallback.within3_top5", func(c string) bool { return within(c, top(5, fallback)) }, all)
		count("whatif.or.first_top5", func(c string) bool { return top(5, or)(first(c)) }, all)

		for _, c := range all {
			if first(c).Page1 {
				w.FoundFirst = append(w.FoundFirst, c)
			}
			if within(c, page1) {
				w.FoundWithin3 = append(w.FoundWithin3, c)
			}
		}
	}
	for _, l := range []struct {
		prefix string
		xs     []float64
	}{{"", lat}, {"all_", latAll}, {"any_", latAny}, {"part_", latPart}} {
		sort.Float64s(l.xs)
		if len(l.xs) == 0 {
			continue
		}
		for _, p := range []struct {
			k string
			q float64
		}{{"p50", .5}, {"p90", .9}, {"p99", .99}} {
			s.Latency[l.prefix+p.k] = round2(l.xs[int(p.q*float64(len(l.xs)-1)+.5)])
		}
		s.Latency[l.prefix+"max"] = round2(l.xs[len(l.xs)-1])
	}
	return s
}

func median(xs []int) int {
	if len(xs) == 0 {
		return 0
	}
	s := append([]int(nil), xs...)
	sort.Ints(s)
	return s[(len(s)-1)/2]
}

func round2(f float64) float64 { return float64(int(f*100+.5)) / 100 }

func writers(s *summary) []string {
	var ws []string
	for w := range s.Writers {
		ws = append(ws, w)
	}
	sort.Strings(ws)
	return ws
}

func cell(v [2]int, key string) string {
	if valueOnly(key) {
		return fmt.Sprint(v[0])
	}
	if v[1] == 0 {
		return "–"
	}
	return fmt.Sprintf("%.0f%% (%d/%d)", 100*float64(v[0])/float64(v[1]), v[0], v[1])
}

func delta(now, base [2]int, key string, ok bool) string {
	if !ok {
		return ""
	}
	if valueOnly(key) {
		if d := now[0] - base[0]; d != 0 {
			return fmt.Sprintf(" **%+d**", d)
		}
		return ""
	}
	if now == base {
		return ""
	}
	pn, pb := 0.0, 0.0
	if now[1] > 0 {
		pn = 100 * float64(now[0]) / float64(now[1])
	}
	if base[1] > 0 {
		pb = 100 * float64(base[0]) / float64(base[1])
	}
	return fmt.Sprintf(" **%+.0fpt**", pn-pb)
}

func report(w io.Writer, now, base *summary, suites []suite) {
	ws := writers(now)
	fmt.Fprintf(w, "# Search eval: %d tickets, %d comments\n\n", now.Load.Tickets, now.Load.Comments)
	if base == nil {
		fmt.Fprintln(w, "No baseline to compare with; run with -update to record one.")
		fmt.Fprintln(w)
	} else if base.Load != now.Load {
		fmt.Fprintf(w, "**The baseline was recorded on a different load (%d tickets, %d comments); deltas are not comparable.**\n\n", base.Load.Tickets, base.Load.Comments)
	}
	fmt.Fprintf(w, "| metric | %s |\n|---|%s\n", strings.Join(ws, " | "), strings.Repeat("---|", len(ws)))
	row := func(key, label string) {
		cells := make([]string, len(ws))
		for i, wr := range ws {
			v := now.Writers[wr].Metrics[key]
			var b [2]int
			ok := false
			if base != nil {
				if bw := base.Writers[wr]; bw != nil {
					b, ok = bw.Metrics[key]
				}
			}
			cells[i] = cell(v, key) + delta(v, b, key, ok)
		}
		fmt.Fprintf(w, "| %s | %s |\n", label, strings.Join(cells, " | "))
	}
	for _, m := range metricOrder {
		if prefix, ok := strings.CutSuffix(m.key, "*"); ok {
			for _, k := range kinds {
				row(prefix+k, fmt.Sprintf(m.label, k))
			}
			continue
		}
		row(m.key, m.label)
	}
	fmt.Fprintf(w, "\nLatency of the agent's search call (in-process loopback, ms): p50 %.2f, p90 %.2f, p99 %.2f, max %.2f",
		now.Latency["p50"], now.Latency["p90"], now.Latency["p99"], now.Latency["max"])
	if base != nil && len(base.Latency) > 0 {
		fmt.Fprintf(w, " (baseline p50 %.2f, p99 %.2f)", base.Latency["p50"], base.Latency["p99"])
	}
	fmt.Fprintln(w)
	if _, ok := now.Latency["any_p50"]; ok {
		fmt.Fprintf(w, "\nBy path: every word matched p50 %.2f / p99 %.2f ms; fell back to any word p50 %.2f / p99 %.2f ms\n",
			now.Latency["all_p50"], now.Latency["all_p99"], now.Latency["any_p50"], now.Latency["any_p99"])
	}
	if _, ok := now.Latency["part_p50"]; ok {
		fmt.Fprintf(w, "Every word, then partial matches: p50 %.2f / p99 %.2f ms\n", now.Latency["part_p50"], now.Latency["part_p99"])
	}

	if base == nil {
		return
	}
	recall := map[string]string{}
	for _, s := range suites {
		for _, c := range s.cases {
			recall[s.writer+"/"+c.ID] = c.Recollection
		}
	}
	fmt.Fprintln(w, "\n## Cases that changed against the baseline (found within 3 searches)")
	for _, wr := range ws {
		bw := base.Writers[wr]
		if bw == nil {
			continue
		}
		gained, lost := diff(now.Writers[wr].FoundWithin3, bw.FoundWithin3)
		fmt.Fprintf(w, "\n**%s**: %d newly found, %d lost\n", wr, len(gained), len(lost))
		for _, l := range []struct {
			sign string
			ids  []string
		}{{"+", gained}, {"−", lost}} {
			for i, id := range l.ids {
				if i == 10 {
					fmt.Fprintf(w, "- %s … and %d more\n", l.sign, len(l.ids)-10)
					break
				}
				fmt.Fprintf(w, "- %s %s: %s\n", l.sign, id, clip(recall[wr+"/"+id], 100))
			}
		}
	}
}

// diff returns what is in now but not base, and in base but not now.
func diff(now, base []string) (gained, lost []string) {
	in := func(xs []string) map[string]bool {
		m := map[string]bool{}
		for _, x := range xs {
			m[x] = true
		}
		return m
	}
	n, b := in(now), in(base)
	for _, x := range now {
		if !b[x] {
			gained = append(gained, x)
		}
	}
	for _, x := range base {
		if !n[x] {
			lost = append(lost, x)
		}
	}
	return gained, lost
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
