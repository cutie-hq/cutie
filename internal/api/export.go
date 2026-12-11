package api

import (
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/model"
)

type exportQuery struct {
	Project string   `query:"project" jsonschema:"only this project's tickets (its prefix, e.g. AUTH); omit or * for every project"`
	Status  []string `query:"status" jsonschema:"status names (repeat or comma list)"`
	Format  string   `query:"format" enum:"jsonl,csv" jsonschema:"jsonl (default): one ticket per line with every field, its comments and its attachments' metadata; csv: one row per ticket, for spreadsheets"`
}

// csvColumns is the CSV export's header row.
var csvColumns = []string{"id", "title", "status", "category", "priority", "assignee", "reporter",
	"labels", "parent", "depends_on", "links", "meta", "created_at", "updated_at", "body"}

// export streams the workspace's tickets as JSON lines or CSV. Errors
// found before the first byte (a bad format, an unknown project or
// status) are the usual JSON error; one after it aborts the response, so
// the client sees a broken stream rather than a short file that looks
// complete.
func (s *Server) export(w http.ResponseWriter, r *http.Request) error {
	v := r.URL.Query()
	format := v.Get("format")
	switch format {
	case "":
		format = "jsonl"
	case "jsonl", "csv":
	default:
		return model.Invalid("unknown format %q", format).WithHint("jsonl or csv")
	}
	q := &engine.Query{Project: v.Get("project")}
	if q.Project == "*" {
		q.Project = ""
	}
	for _, st := range v["status"] {
		for p := range strings.SplitSeq(st, ",") {
			if p = strings.TrimSpace(p); p != "" {
				q.Statuses = append(q.Statuses, p)
			}
		}
	}

	var (
		started bool
		gz      *gzip.Writer
		enc     *json.Encoder
		cw      *csv.Writer
	)
	start := func() {
		started = true
		hd := w.Header()
		if format == "csv" {
			hd.Set("Content-Type", "text/csv; charset=utf-8")
		} else {
			hd.Set("Content-Type", "application/x-ndjson")
		}
		hd.Set("Content-Disposition", `attachment; filename="cutie-export.`+format+`"`)
		var out io.Writer = w
		if acceptsGzip(r.Header.Get("Accept-Encoding")) {
			hd.Set("Content-Encoding", "gzip")
			hd.Add("Vary", "Accept-Encoding")
			gz, _ = gzip.NewWriterLevel(w, gzip.BestSpeed)
			out = gz
		}
		w.WriteHeader(http.StatusOK)
		if format == "csv" {
			cw = csv.NewWriter(out)
			_ = cw.Write(csvColumns)
		} else {
			enc = json.NewEncoder(out)
			enc.SetEscapeHTML(false)
		}
	}
	err := s.Svc.Export(r.Context(), actor(r), q, func(t *engine.View) error {
		if !started {
			start()
		}
		if cw != nil {
			return cw.Write(csvRow(t))
		}
		return enc.Encode(t)
	})
	if err != nil && !started {
		return err
	}
	if err == nil && !started {
		start() // no tickets: the CSV still has its header
	}
	if err == nil && cw != nil {
		cw.Flush()
		err = cw.Error()
	}
	if err == nil && gz != nil {
		err = gz.Close()
	}
	if err != nil {
		slog.Warn("export aborted", "workspace", actor(r).Workspace, "err", err)
		panic(http.ErrAbortHandler)
	}
	return nil
}

// csvRow flattens an export line: lists joined with commas, links as
// type=target joined with spaces, meta as its JSON.
func csvRow(t *engine.View) []string {
	links := make([]string, len(t.Links))
	for i, l := range t.Links {
		to := l.Target
		if l.URL != "" {
			to = l.URL
		}
		links[i] = l.Type + "=" + to
	}
	row := []string{t.ID, t.Title, t.Status, t.Category, strconv.Itoa(int(*t.Priority)), t.Assignee, t.Reporter,
		strings.Join(t.Labels, ","), t.Parent, strings.Join(t.DependsOn, ","), strings.Join(links, " "), string(t.Meta),
		t.CreatedAt.Format(time.RFC3339Nano), t.UpdatedAt.Format(time.RFC3339Nano), t.Body}
	for i, c := range row {
		row[i] = csvSafe(c)
	}
	return row
}

// acceptsGzip reports whether an Accept-Encoding header lists gzip with a
// nonzero quality ("gzip;q=0" refuses it).
func acceptsGzip(h string) bool {
	for _, part := range strings.Split(h, ",") {
		name, params, _ := strings.Cut(part, ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		k, v, ok := strings.Cut(strings.TrimSpace(params), "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "q") {
			return true
		}
		q, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return err == nil && q > 0
	}
	return false
}

// csvSafe defuses a cell a spreadsheet would run as a formula (CSV
// injection) by prefixing it with an apostrophe.
func csvSafe(c string) string {
	if c != "" && strings.ContainsRune("=+-@\t\r\n", rune(c[0])) {
		return "'" + c
	}
	return c
}

// errExported stops the comment scan once every line is written.
var errExported = errors.New("exported")

// Export calls fn with every ticket q's project and status clauses match,
// oldest first, as an export line: engine.ExportFields plus comments.
// Ticket state is one in-memory read, released before fn runs; comments
// then stream from the store up to that read's seq, so they can trail it
// by a group commit but never run ahead of it.
func (s *Service) Export(ctx context.Context, a model.Actor, q *engine.Query, fn func(*engine.View) error) error {
	h, err := s.handle(ctx, a, model.ScopeRead)
	if err != nil {
		return err
	}
	var ns []uint32
	var vs []engine.View
	var seq uint64
	if err := h.Tenant.Read(func(st *engine.State) error {
		var err error
		ns, vs, err = st.Export(q)
		seq = st.Seq()
		return err
	}); err != nil {
		return err
	}
	// Merge-join the views with the comments, both in ticket order: a view
	// is complete once a comment on a later ticket arrives.
	i := 0
	emit := func(before uint64) error {
		for ; i < len(vs) && uint64(ns[i]) < before; i++ {
			if err := fn(&vs[i]); err != nil {
				return err
			}
			vs[i] = engine.View{} // written: let it go
		}
		return nil
	}
	err = h.DB.EachComment(ctx, seq, func(c model.Comment) error {
		if err := emit(uint64(c.N)); err != nil {
			return err
		}
		if i == len(vs) {
			return errExported
		}
		if ns[i] == c.N {
			vs[i].Comments = append(vs[i].Comments, c)
		}
		return nil
	})
	if err != nil && !errors.Is(err, errExported) {
		return err
	}
	return emit(1 << 32)
}
