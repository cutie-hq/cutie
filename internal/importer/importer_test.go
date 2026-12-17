package importer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/client"
	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/model"
	"github.com/cutie-hq/cutie/internal/tenant"
)

// server is a real API server (SQLite in a temp dir) with project T and an
// admin token.
func server(t *testing.T) *client.Client {
	t.Helper()
	dir := t.TempDir()
	ctl, err := control.Open(filepath.Join(dir, "system.db"))
	if err != nil {
		t.Fatal(err)
	}
	reg, err := tenant.NewRegistry(dir, tenant.Options{})
	if err != nil {
		t.Fatal(err)
	}
	w, _ := ctl.CreateWorkspace("acme")
	tok, _, _ := ctl.CreateToken(w.ID, "root", model.ScopeAdmin)
	svc := &api.Service{Ctl: ctl, Reg: reg}
	a := model.Actor{Workspace: w.ID, Name: "root", Scope: model.ScopeAdmin}
	if _, err := svc.Write(context.Background(), a, model.ScopeAdmin, "", func(tx *engine.Tx) (any, error) {
		return tx.CreateProject(&engine.ProjectInput{Prefix: "T", Name: "T"})
	}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer((&api.Server{Svc: svc}).Handler())
	t.Cleanup(func() { srv.Close(); reg.Close(); ctl.Close() })
	return client.New(srv.URL, tok)
}

// failing fails its nth batch call (1-based), as a dropped connection would.
type failing struct {
	Dest
	n, calls int
}

func (f *failing) Batch(ctx context.Context, ops []json.RawMessage) error {
	if f.calls++; f.calls == f.n {
		return errors.New("connection reset")
	}
	return f.Dest.Batch(ctx, ops)
}

// records is a source of n tickets, each depending on the next one up
// (always a forward reference) and with one comment.
func records(n int) []Record {
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	var out []Record
	for i := 1; i <= n; i++ {
		r := Record{ID: fmt.Sprintf("T-%d", i), Num: uint32(i), Project: "T", Title: fmt.Sprint("ticket ", i),
			Status: "todo", CreatedAt: at.Add(time.Duration(i) * time.Minute),
			Comments: []Comment{{Author: "anna", Body: "note", CreatedAt: at}}}
		if i < n {
			r.DependsOn = []string{fmt.Sprintf("T-%d", i+1)}
		}
		out = append(out, r)
	}
	return out
}

// tickets is the destination's T export, by id.
func tickets(t *testing.T, c *client.Client) map[string]map[string]any {
	t.Helper()
	var buf strings.Builder
	if err := c.Download(context.Background(), "/v1/export?project=T", &buf); err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]any{}
	dec := json.NewDecoder(strings.NewReader(buf.String()))
	for dec.More() {
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			t.Fatal(err)
		}
		out[m["id"].(string)] = m
	}
	return out
}

// A failure partway leaves a prefix imported; the same run again skips it
// by meta.import and finishes, with no duplicates, and the forward
// dependency whose target landed in the failed batch is still added.
func TestResume(t *testing.T) {
	c := server(t)
	recs := records(9)
	// 2 ops a ticket (create, comment) plus its referrer's deferred
	// dependency: 3 tickets a batch.
	o := Options{Source: "cutie", Project: "T", MaxOps: 9}
	_, err := Run(context.Background(), &failing{Dest: ClientDest{c}, n: 2}, recs, o)
	if err == nil || !strings.Contains(err.Error(), "batch 2 of 3 failed: connection reset\n3 tickets imported before it; fix the cause if it is in the source, then run the same command again to resume") {
		t.Fatalf("first run: %v", err)
	}
	if got := tickets(t, c); len(got) != 3 || got["T-3"] == nil {
		t.Fatalf("after the failure: %v", got)
	}
	r, err := Run(context.Background(), ClientDest{c}, recs, o)
	if err != nil {
		t.Fatal(err)
	}
	if r.Skipped != 3 || len(r.Created) != 6 || r.Created[0] != 4 || r.Batches != 2 {
		t.Fatalf("resume: %+v", r)
	}
	got := tickets(t, c)
	if len(got) != 9 {
		t.Fatalf("%d tickets after the resume", len(got))
	}
	for i := 1; i <= 9; i++ {
		tk := got[fmt.Sprintf("T-%d", i)]
		deps, _ := tk["depends_on"].([]any)
		if i < 9 && (len(deps) != 1 || deps[0] != fmt.Sprintf("T-%d", i+1)) || len(tk["comments"].([]any)) != 1 {
			t.Fatalf("T-%d: %v", i, tk)
		}
	}
	r, err = Run(context.Background(), ClientDest{c}, recs, o)
	if err != nil || r.Skipped != 9 || len(r.Created) != 0 || r.Batches != 0 {
		t.Fatalf("third run: %+v %v", r, err)
	}
}

// Refusals happen before any write and say what to do.
func TestRefusals(t *testing.T) {
	c := server(t)
	ctx := context.Background()
	o := Options{Source: "cutie", Project: "T"}
	check := func(what string, recs []Record, o Options, want string) {
		t.Helper()
		if _, err := Run(ctx, ClientDest{c}, recs, o); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v, want %q", what, err, want)
		}
		if n := len(tickets(t, c)); n != 0 {
			t.Fatalf("%s wrote %d tickets", what, n)
		}
	}
	recs := records(3)
	recs[1].Status, recs[1].Category = "triage", "todo"
	check("unknown status", recs, o, "no destination status for triage (it has backlog, todo, in_progress, in_review, done, cancelled): map each with --map-status")
	o.MapStatus = map[string]string{"triage": "nope"}
	check("bad --map-status", recs, o, `--map-status triage=nope: no status "nope"`)

	recs = records(3)
	recs[2].DependsOn = []string{"T-1"}
	check("cycle", recs, Options{Source: "cutie", Project: "T"}, "the source has loops, which cutie refuses; break them in the source first: depends_on T-1 → T-2 → T-3 → T-1")
	check("unknown project", records(1), Options{Source: "cutie", Project: "x"}, `no project "x" in the destination (it has T): create it first, e.g. qt project add X <name>`)
	check("unknown project, --global", records(1), Options{Source: "cutie", Project: "x", Command: "qt --global"}, "create it first, e.g. qt --global project add X <name>")
	check("bad --map-user", records(1), Options{Source: "cutie", Project: "T", MapUser: map[string]string{"anna": "zed"}}, "--map-user anna=zed: zed is not a member")

	// What the server would refuse for its size is refused up front, not
	// partway: a number over the cap, and a comment or meta that the
	// outcome line or meta.import pushes over the limit.
	o = Options{Source: "cutie", Project: "T"}
	recs = records(3)
	recs[2].Num, recs[2].ID = engine.MaxNum+1, fmt.Sprint("T-", engine.MaxNum+1)
	check("number over the cap", recs, o, fmt.Sprintf("ticket numbers above %d can't be kept: T-%d", engine.MaxNum, engine.MaxNum+1))
	recs = records(3)
	recs[1].Comments[0].Body, recs[1].Comments[0].Outcome = strings.Repeat("x", engine.MaxComment-5), "passed"
	recs[2].Meta = json.RawMessage(`{"k":"` + strings.Repeat("x", engine.MaxMeta-10) + `"}`)
	check("too large", recs, o, "too large for cutie: T-2's comment 1 (over 65536 bytes), T-3's meta with meta.import (over 65536 bytes)")
	// So is what it would refuse as invalid: a blank title, and a
	// reporter, comment author or time it doesn't take as attribution.
	recs = records(3)
	recs[0].Title, recs[1].Reporter = "  ", "me"
	recs[1].Comments[0].CreatedAt = time.Now().Add(time.Hour)
	check("invalid", recs, o, `cutie refuses T-1's title (blank), T-2's reporter or created_at (author "me": 1-64 characters`)
	check("invalid, comment time", recs, o, "T-2's comment 1 author or created_at (created_at ")

	// A dropped reference is reported, and a category maps when it is the
	// only status of its kind.
	recs = records(1)
	recs[0].Parent, recs[0].Status, recs[0].Category = "T-99", "shipped", "done"
	r, err := Run(ctx, ClientDest{c}, recs, Options{Source: "cutie", Project: "T", DryRun: true})
	if err != nil || len(r.Dropped) != 1 || r.Dropped[0] != "T-1 parent T-99 (not in the source)" || r.Statuses[0].To != "done" {
		t.Fatalf("dry run: %+v %v", r, err)
	}

	// A category alone with several statuses (active) maps by the key
	// the refusal names.
	recs = records(1)
	recs[0].Status, recs[0].Category = "", "active"
	check("category with several statuses", recs, o, "no destination status for (active)")
	o.MapStatus = map[string]string{"(active)": "in_review"}
	if r, err := Run(ctx, ClientDest{c}, recs, Options{Source: "cutie", Project: "T", MapStatus: o.MapStatus, DryRun: true}); err != nil || r.Statuses[0].To != "in_review" {
		t.Fatalf("category mapped: %+v %v", r, err)
	}

	// Strict labels compare as the server stores them (trimmed, lower case).
	if err := c.Do(ctx, "PATCH", "/v1/settings", map[string]any{"strict_labels": true}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Do(ctx, "POST", "/v1/labels", map[string]any{"labels": []string{"area:api"}}, nil); err != nil {
		t.Fatal(err)
	}
	recs = records(1)
	recs[0].Labels = []string{" AREA:API"}
	if _, err := Run(ctx, ClientDest{c}, recs, Options{Source: "cutie", Project: "T", DryRun: true}); err != nil {
		t.Fatalf("strict labels: %v", err)
	}
	recs[0].Labels = []string{"area:web"}
	check("unknown label", recs, Options{Source: "cutie", Project: "T"}, "the destination has strict labels and lacks area:web")
}

// A number a deleted ticket used is invisible to the pre-flight check; the
// server refuses it in the first batch, so nothing lands, and the error
// lists every ticket below the next number.
func TestDeletedNumbers(t *testing.T) {
	c := server(t)
	ctx := context.Background()
	var w struct {
		ID      string `json:"id"`
		Version uint64 `json:"version"`
	}
	for range 2 {
		if err := c.Do(ctx, "POST", "/v1/tickets", map[string]any{"title": "x"}, &w); err != nil {
			t.Fatal(err)
		}
		if err := c.Do(ctx, "DELETE", fmt.Sprintf("/v1/tickets/%s?if_version=%d", w.ID, w.Version), nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	_, err := Run(ctx, ClientDest{c}, records(4), Options{Source: "cutie", Project: "T", MaxOps: 3})
	if err == nil || err.Error() != "T's next number is 3 (deleted tickets used the ones below it), and numbers are kept: T-1, T-2 would collide; nothing was imported" {
		t.Fatalf("deleted numbers: %v", err)
	}
	if n := len(tickets(t, c)); n != 0 {
		t.Fatalf("wrote %d tickets", n)
	}
}

// A meta.import the team wrote itself, in another shape, is not an import's
// provenance, and doesn't stop the destination from being read.
func TestForeignMetaImport(t *testing.T) {
	c := server(t)
	ctx := context.Background()
	for _, meta := range []string{`{"import":"from-jira"}`, `{"import":{"source":"jira","id":10023}}`} {
		if err := c.Do(ctx, "POST", "/v1/tickets", map[string]any{"title": "x", "meta": json.RawMessage(meta)}, nil); err != nil {
			t.Fatal(err)
		}
	}
	ex, err := ClientDest{c}.Existing(ctx, "T")
	if err != nil || len(ex) != 2 || ex[0].Import != nil || ex[1].Import != nil {
		t.Fatalf("existing: %+v %v", ex, err)
	}
}

// FromCutie reads qt export's lines strictly.
func TestFromCutie(t *testing.T) {
	recs, err := FromCutie(strings.NewReader(`{"id":"T-2","title":"a","status":"todo","category":"todo","priority":1,"links":[{"type":"mr","url":"https://x"}],"comments":[{"id":1,"author":"anna","body":"b","outcome":"passed","created_at":"2026-12-01T09:00:00Z"}],"attachments":[{"id":1,"name":"a.png","size":3,"content_type":"image/png","sha256":"x","author":"anna","created_at":"2026-12-01T09:00:00Z"}],"created_at":"2026-12-01T09:00:00Z","updated_at":"2026-12-01T09:00:00Z"}
`))
	if err != nil || len(recs) != 1 || recs[0].Num != 2 || recs[0].Project != "T" || recs[0].Attachments != 1 || recs[0].Comments[0].Outcome != "passed" || recs[0].Links[0].URL != "https://x" {
		t.Fatalf("%+v %v", recs, err)
	}
	for in, want := range map[string]string{
		`{"id":"T-1","title":"a","status":"todo","ready":true}`: `line 1: json: unknown field "ready"`,
		`{"id":"x","title":"a","status":"todo"}`:                `line 1: id "x" is not a ticket id like T-12`,
		"{\"id\":\"T-1\",\"title\":\"a\"}\n{\"id\":\"T-2\"}":    "line 2 (T-2): no title",
		`{"id":"T-1","title":"a","priority":5}`:                 "line 1 (T-1): priority 5 (0-3, 0 most urgent)",
		`{"id":"T-1","title":"a","category":"doing"}`:           `line 1 (T-1): category "doing" (todo, active, done or cancelled)`,
		`{"id":"T-1","title":"a","comments":[{"author":"x"}]}`:  "line 1 (T-1): comment 1 has no body",
		`{"id":"T-1","title":"a","comments":[{"text":"x"}]}`:    `line 1: json: unknown field "text"`,
		// Blank lines count: the line is the file's, not the n-th ticket.
		"\n{\"id\":\"T-1\",\"title\":\"a\"}\n\n\r\n{\"id\":\"T-2\"}":           "line 5 (T-2): no title",
		"{\"id\":\"T-1\",\"title\":\"a\"}\n\n{\"id\":\"T-2\",\"titel\":\"b\"}": `line 3: json: unknown field "titel"`,
	} {
		if _, err := FromCutie(strings.NewReader(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", in, err, want)
		}
	}
}

// A hand-written file needs only id and title per line (the Import guide's
// input contract): no status means the ready status, a category alone maps
// when it is the only status of its kind, and a comment needs only a body
// (with no author, the importer posts it).
// It imports, and a re-run skips it all.
func TestMinimalInput(t *testing.T) {
	c := server(t)
	recs, err := FromCutie(strings.NewReader(`{"id":"T-1","title":"Set up the repo"}
{"id":"T-2","title":"Write the API","depends_on":["T-1"],"labels":["area:api"],"priority":1}
{"id":"T-3","title":"Ship it","category":"done","comments":[{"body":"Released"}]}
`))
	if err != nil {
		t.Fatal(err)
	}
	o := Options{Source: "cutie", Project: "T"}
	r, err := Run(context.Background(), ClientDest{c}, recs, o)
	if err != nil || len(r.Created) != 3 {
		t.Fatalf("import: %+v %v", r, err)
	}
	got := tickets(t, c)
	if got["T-1"]["status"] != "todo" || got["T-1"]["priority"] != float64(2) || got["T-3"]["status"] != "done" ||
		fmt.Sprint(got["T-2"]["depends_on"]) != "[T-1]" || fmt.Sprint(got["T-2"]["labels"]) != "[area:api]" || got["T-2"]["priority"] != float64(1) {
		t.Fatalf("tickets: %v", got)
	}
	if cm := got["T-3"]["comments"].([]any)[0].(map[string]any); cm["body"] != "Released" || cm["author"] != "root" {
		t.Fatalf("comment: %v", cm)
	}
	if imp := got["T-1"]["meta"].(map[string]any)["import"]; fmt.Sprint(imp) != "map[id:T-1 source:cutie]" {
		t.Fatalf("meta.import: %v", imp)
	}
	if r, err := Run(context.Background(), ClientDest{c}, recs, o); err != nil || r.Skipped != 3 || len(r.Created) != 0 {
		t.Fatalf("re-run: %+v %v", r, err)
	}
}
