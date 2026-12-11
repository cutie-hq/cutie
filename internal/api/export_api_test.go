package api_test

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/engine"
)

// exportLines splits a JSON-lines export into its raw lines and their
// tickets, failing on a line that is not exactly an engine.View.
func exportLines(t *testing.T, raw string) ([]string, []engine.View) {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
	if raw == "" {
		return nil, nil
	}
	vs := make([]engine.View, len(lines))
	for i, l := range lines {
		d := json.NewDecoder(strings.NewReader(l))
		d.DisallowUnknownFields()
		if err := d.Decode(&vs[i]); err != nil {
			t.Fatalf("line %d %q: %v", i+1, l, err)
		}
		if _, err := d.Token(); err != io.EOF {
			t.Fatalf("line %d %q: more than one JSON value", i+1, l)
		}
	}
	return lines, vs
}

func exportIDs(vs []engine.View) []string {
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = v.ID
	}
	return out
}

// GET /v1/export streams every field of every matching ticket, with its
// comments and attachment metadata, oldest first; the CSV flattens the
// same tickets. A read token is enough (T-183).
func TestExport(t *testing.T) {
	e := newEnv(t)
	epic := e.newTicket(e.agent, map[string]any{"title": "Auth epic", "labels": []string{"kind:epic"}})
	child := e.newTicket(e.agent, map[string]any{
		"title": `=HYPERLINK("x")`, "body": "- step one\nline two", "parent": epic, "priority": 0,
		"labels": []string{"area:api", "kind:bug"}, "assignee": "agent-1", "meta": map[string]any{"src": "gh#4"},
		"links": []map[string]any{{"type": "relates", "id": epic}, {"type": "mr", "url": "https://example.com/pr/1"}},
	})
	dep := e.newTicket(e.agent, map[string]any{"title": "Session API", "parent": epic, "depends_on": []string{child}, "status": "in_review"})
	addProject(t, e.svc, e.ws, "OPS")
	ops := e.newTicket(e.agent, map[string]any{"title": "Rotate keys", "project": "OPS"})
	for _, c := range []struct{ id, body string }{{child, "first"}, {dep, "on dep"}, {child, "second"}, {ops, "ops note"}} {
		if r := e.do(e.agent, "POST", "/v1/tickets/"+c.id+"/comments", map[string]any{"body": c.body}); r.code != 201 {
			t.Fatalf("comment: %d %s", r.code, r.raw)
		}
	}
	if r := e.do(e.agent, "PUT", "/v1/tickets/"+child+"/attachments?name=notes.txt", "hello"); r.code != 201 {
		t.Fatalf("attach: %d %s", r.code, r.raw)
	}

	r := e.do(e.read, "GET", "/v1/export", nil)
	if r.code != 200 || r.header.Get("Content-Type") != "application/x-ndjson" || r.header.Get("Content-Disposition") != `attachment; filename="cutie-export.jsonl"` {
		t.Fatalf("export: %d %v %s", r.code, r.header, r.raw)
	}
	lines, vs := exportLines(t, r.raw)
	if got := exportIDs(vs); !slices.Equal(got, []string{epic, child, dep, ops}) {
		t.Fatalf("ids = %v", got)
	}
	for _, l := range lines {
		// Computed and in-flight fields stay out; nothing is null.
		for _, k := range []string{`"ready"`, `"version"`, `"children"`, `"unblocks"`, `"blocked_by"`, `"lease"`, "null"} {
			if strings.Contains(l, k) {
				t.Errorf("line has %s: %s", k, l)
			}
		}
	}
	c := vs[1]
	if c.Title != `=HYPERLINK("x")` || c.Body != "- step one\nline two" || c.Status != "todo" || c.Category != "todo" ||
		c.Priority == nil || *c.Priority != 0 || c.Assignee != "agent-1" || c.Reporter != "agent-1" || c.Parent != epic ||
		!slices.Equal(c.Labels, []string{"area:api", "kind:bug"}) || c.CreatedAt == nil || c.UpdatedAt == nil {
		t.Fatalf("child: %s", lines[1])
	}
	if len(c.Links) != 2 || c.Links[0] != (engine.LinkView{Type: "relates", Target: epic}) || c.Links[1] != (engine.LinkView{Type: "mr", URL: "https://example.com/pr/1"}) {
		t.Fatalf("links: %+v", c.Links)
	}
	if !bytes.Equal(c.Meta, []byte(`{"src":"gh#4"}`)) {
		t.Fatalf("meta: %s", c.Meta)
	}
	if len(c.Comments) != 2 || c.Comments[0].Body != "first" || c.Comments[1].Body != "second" || c.Comments[0].Author != "agent-1" || c.Comments[0].ID == 0 {
		t.Fatalf("child comments: %+v", c.Comments)
	}
	if len(c.Attachments) != 1 || c.Attachments[0].Name != "notes.txt" || c.Attachments[0].Size != 5 {
		t.Fatalf("attachments: %+v", c.Attachments)
	}
	if d := vs[2]; !slices.Equal(d.DependsOn, []string{child}) || d.Status != "in_review" || d.Category != "active" ||
		len(d.Comments) != 1 || d.Comments[0].Body != "on dep" {
		t.Fatalf("dep: %s", lines[2])
	}
	if len(vs[0].Comments) != 0 || len(vs[3].Comments) != 1 || vs[3].Comments[0].Body != "ops note" {
		t.Fatalf("comments on epic/ops: %s / %s", lines[0], lines[3])
	}

	// Filters: project (* is every one), status (repeat or comma list).
	for q, want := range map[string][]string{
		"project=OPS":                          {ops},
		"project=*":                            {epic, child, dep, ops},
		"status=in_review":                     {dep},
		"project=T&status=in_review,todo":      {epic, child, dep},
		"project=T&status=todo&status=backlog": {epic, child},
		"project=OPS&status=done":              nil,
	} {
		r := e.do(e.read, "GET", "/v1/export?"+q, nil)
		if r.code != 200 {
			t.Fatalf("%s: %d %s", q, r.code, r.raw)
		}
		if _, vs := exportLines(t, r.raw); !slices.Equal(exportIDs(vs), want) {
			t.Errorf("%s: %v, want %v", q, exportIDs(vs), want)
		}
	}
	for _, q := range []string{"format=xml", "status=nope", "project=NOPE"} {
		if r := e.do(e.read, "GET", "/v1/export?"+q, nil); r.code != 400 || r.errCode() != "invalid" {
			t.Errorf("%s: %d %s", q, r.code, r.raw)
		}
	}

	r = e.do(e.read, "GET", "/v1/export?format=csv", nil)
	if r.code != 200 || r.header.Get("Content-Type") != "text/csv; charset=utf-8" {
		t.Fatalf("csv: %d %v", r.code, r.header)
	}
	rows, err := csv.NewReader(strings.NewReader(r.raw)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 5 || strings.Join(rows[0], ",") != "id,title,status,category,priority,assignee,reporter,labels,parent,depends_on,links,meta,created_at,updated_at,body" {
		t.Fatalf("csv: %q", rows)
	}
	col := func(row []string, name string) string { return row[slices.Index(rows[0], name)] }
	cr := rows[2]
	for name, want := range map[string]string{
		"id": child, "title": `'=HYPERLINK("x")`, "status": "todo", "priority": "0", "assignee": "agent-1",
		"labels": "area:api,kind:bug", "parent": epic, "links": "relates=" + epic + " mr=https://example.com/pr/1",
		"meta": `{"src":"gh#4"}`, "body": "'- step one\nline two", "created_at": c.CreatedAt.Format("2006-01-02T15:04:05.999999999Z07:00"),
	} {
		if got := col(cr, name); got != want {
			t.Errorf("csv %s = %q, want %q", name, got, want)
		}
	}
	if got := col(rows[3], "depends_on"); got != child {
		t.Errorf("csv depends_on = %q", got)
	}
	// No tickets: the header alone.
	if r := e.do(e.read, "GET", "/v1/export?format=csv&project=OPS&status=done", nil); r.code != 200 || r.raw != strings.Join(rows[0], ",")+"\n" {
		t.Fatalf("empty csv: %d %q", r.code, r.raw)
	}
}

func TestExportEncodingAndCSVGuard(t *testing.T) {
	for h, want := range map[string]bool{
		"": false, "gzip": true, "deflate, gzip": true, "GZIP;q=0.5": true,
		"gzip;q=0": false, "gzip; q=0.000": false, "br, gzip;q=0": false, "gzipx": false,
	} {
		if got := api.AcceptsGzip(h); got != want {
			t.Errorf("acceptsGzip(%q) = %v, want %v", h, got, want)
		}
	}
	for c, want := range map[string]string{
		"=1+1": "'=1+1", "\n=1+1": "'\n=1+1", "\r@x": "'\r@x", "plain": "plain", "": "",
	} {
		if got := api.CSVSafe(c); got != want {
			t.Errorf("csvSafe(%q) = %q, want %q", c, got, want)
		}
	}
}
