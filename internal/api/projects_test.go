package api_test

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A new workspace has no projects: there is no default prefix, and a create
// says how to make the first project.
func TestEmptyWorkspaceNeedsAProject(t *testing.T) {
	e := newBareEnv(t)
	snap := e.do(e.read, "GET", "/v1/snapshot", nil)
	if ps, ok := snap.body["projects"].([]any); snap.code != 200 || !ok || len(ps) != 0 {
		t.Fatalf("snapshot projects = %s", snap.raw)
	}
	r := e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "x"})
	if r.code != 400 || r.errCode() != "invalid" || !strings.Contains(r.raw, "qt project add") {
		t.Fatalf("create with no projects: %d %s", r.code, r.raw)
	}
	if r := e.do(e.admin, "POST", "/v1/projects", map[string]any{"prefix": "web", "name": "Web"}); r.code != 201 || r.raw != `{"id":1,"prefix":"WEB","name":"Web"}`+"\n" {
		t.Fatalf("create project: %d %q", r.code, r.raw)
	}
	if r := e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "x"}); r.code != 201 || r.body["id"] != "WEB-1" {
		t.Fatalf("create on the only project: %d %s", r.code, r.raw)
	}
	if r := e.do(e.read, "GET", "/v1/tickets/1", nil); r.code != 200 || r.body["id"] != "WEB-1" {
		t.Fatalf("bare id with one project: %d %s", r.code, r.raw)
	}
}

// Change feeds filter by project and by ids, which are canonicalised
// against the workspace.
func TestChangesProjectFilter(t *testing.T) {
	e := newEnv(t)
	addProject(t, e.svc, e.ws, "OPS")
	for _, b := range []map[string]any{
		{"project": "T", "title": "a"}, {"project": "OPS", "title": "b"}, {"project": "T", "title": "c"},
	} {
		if r := e.do(e.agent, "POST", "/v1/tickets", b); r.code != 201 {
			t.Fatal(r.raw)
		}
	}
	ids := func(path string) string {
		t.Helper()
		r := e.do(e.read, "GET", path, nil)
		if r.code != 200 {
			t.Fatalf("%s: %d %s", path, r.code, r.raw)
		}
		var out []string
		for _, ev := range r.body["events"].([]any) {
			out = append(out, ev.(map[string]any)["id"].(string))
		}
		return strings.Join(out, " ")
	}
	if got := ids("/v1/changes?since=0&project=t"); got != "T-1 T-2" {
		t.Fatalf("project=t: %s", got)
	}
	if got := ids("/v1/changes?since=0&ids=ops-01,T-9"); got != "OPS-1" {
		t.Fatalf("ids: %s", got)
	}
	for _, q := range []string{"project=NOPE", "ids=1", "project=T&project=OPS"} {
		if r := e.do(e.read, "GET", "/v1/changes?since=0&"+q, nil); r.code != 400 || r.errCode() != "invalid" {
			t.Errorf("%s: %d %s", q, r.code, r.raw)
		}
	}
	if r := e.do(e.read, "GET", "/v1/watch?since=0&project=NOPE", nil); r.code != 400 {
		t.Errorf("watch with unknown project: %d %s", r.code, r.raw)
	}

	// SSE: only the project's ticket events arrive.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", e.srv.URL+"/v1/watch?project=OPS", nil)
	req.Header.Set("Authorization", "Bearer "+e.agent)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	// Joined on every exit path, ahead of the cleanup that closes the server
	// (T-156, T-159).
	errc := make(chan error, 1)
	go func() {
		for _, body := range []map[string]any{
			{"project": "T", "title": "skip"},
			{"project": "OPS", "title": "watched"},
		} {
			r, err := e.doErr(e.agent, "POST", "/v1/tickets", body)
			if err == nil && r.code != 201 {
				err = fmt.Errorf("create %v: %d %s", body, r.code, r.raw)
			}
			if err != nil {
				errc <- err
				return
			}
		}
		errc <- nil
	}()
	defer func() {
		if err := <-errc; err != nil {
			t.Errorf("background create: %v", err)
		}
	}()
	sc := bufio.NewScanner(res.Body)
	for sc.Scan() {
		if line := sc.Text(); strings.HasPrefix(line, "data: ") {
			if !strings.Contains(line, `"id":"OPS-2"`) {
				t.Fatalf("unexpected event %s", line)
			}
			return
		}
	}
	t.Fatalf("stream ended: %v", sc.Err())
}
