package api_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/model"
)

var update = flag.Bool("update", false, "rewrite docs/openapi.json from the route table")

var goldenSpec = filepath.Join("..", "..", "docs", "openapi.json")

// TestOpenAPIGolden keeps docs/openapi.json (the input to the web UI's
// generated types) in step with the code. Regenerate with `make openapi`.
func TestOpenAPIGolden(t *testing.T) {
	got := append(api.OpenAPI(), '\n')
	if *update {
		if err := os.WriteFile(goldenSpec, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(goldenSpec)
	if err != nil {
		t.Fatalf("%v (run `make openapi`)", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("docs/openapi.json is stale: run `make openapi`")
	}
}

func TestOpenAPIServed(t *testing.T) {
	e := newEnv(t)
	r := e.do("", "GET", "/v1/openapi.json", nil)
	if r.code != 200 || r.body["openapi"] != "3.1.0" {
		t.Fatalf("served spec: %d %.200s", r.code, r.raw)
	}
}

// TestOpenAPIConformance drives every documented operation against a real
// server and validates each request it sends and each response it gets
// against the spec. Handlers return `any`, so this is what proves the
// documented response types are the ones actually sent — and a new route
// fails here until it is exercised.
func TestOpenAPIConformance(t *testing.T) {
	e := newEnv(t)
	var spec map[string]any
	if err := json.Unmarshal(api.OpenAPI(), &spec); err != nil {
		t.Fatal(err)
	}
	v := &validator{root: spec}
	covered := map[string]bool{}

	// call sends a request for the documented operation key ("POST
	// /v1/tickets/{id}"), validates both bodies and returns the response.
	call := func(opKey, tok, path, body string, wantCode int, hdr ...string) resp {
		t.Helper()
		method, tmpl, _ := strings.Cut(opKey, " ")
		o, ok := spec["paths"].(map[string]any)[tmpl].(map[string]any)[strings.ToLower(method)].(map[string]any)
		if !ok {
			t.Fatalf("%s is not in the spec", opKey)
		}
		if body != "" {
			rb, ok := o["requestBody"].(map[string]any)
			if !ok {
				t.Fatalf("%s: sent a body but the spec has none", opKey)
			}
			var x any
			if err := json.Unmarshal([]byte(body), &x); err != nil {
				t.Fatalf("%s: test body: %v", opKey, err)
			}
			if errs := v.check("request", jsonSchema(rb), x); errs != nil {
				t.Errorf("%s request %s:\n  %s", opKey, body, strings.Join(errs, "\n  "))
			}
		}
		var b any
		if body != "" {
			b = body
		}
		r := e.do(tok, method, path, b, hdr...)
		if r.code != wantCode {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, r.code, wantCode, r.raw)
		}
		res := o["responses"].(map[string]any)
		ro, ok := res[strconv.Itoa(r.code)].(map[string]any)
		if !ok {
			ro = v.resolve(res["default"].(map[string]any))
		}
		if s := jsonSchema(ro); s != nil {
			var x any
			if err := json.Unmarshal([]byte(r.raw), &x); err != nil {
				t.Fatalf("%s: response is not JSON: %s", opKey, r.raw)
			}
			if errs := v.check("response", s, x); errs != nil {
				t.Errorf("%s %d response %s:\n  %s", opKey, r.code, r.raw, strings.Join(errs, "\n  "))
			}
		} else if strings.TrimSpace(r.raw) != "" {
			t.Errorf("%s: spec has no body for %d but got %s", opKey, r.code, r.raw)
		}
		covered[opKey] = true
		return r
	}
	same := []string{"Sec-Fetch-Site", "same-origin"}
	// noBody checks that a body-less route rejects a body field rather than
	// ignoring it (T-37, T-61).
	noBody := func(tok, method, path, field string, hdr ...string) {
		t.Helper()
		r := e.do(tok, method, path, `{"`+field+`":1}`, hdr...)
		if r.code != 400 || !strings.Contains(r.raw, `unknown field \"`+field+`\"`) {
			t.Fatalf("%s %s with a %s body: got %d %s, want 400 unknown field", method, path, field, r.code, r.raw)
		}
	}

	call("POST /v1/session", "", "/v1/session", fmt.Sprintf(`{"token":%q}`, e.agent), 200, same...)
	noBody("", "DELETE", "/v1/session", "x", same...)
	call("DELETE /v1/session", "", "/v1/session", "", 204, same...)
	call("GET /v1/me", e.agent, "/v1/me", "", 200)

	// A fresh workspace: no tickets, no labels. Empty lists must be [],
	// never null (the web UI maps over them).
	call("GET /v1/snapshot", e.agent, "/v1/snapshot", "", 200)
	call("GET /v1/agents/passed", e.agent, "/v1/agents/passed", "", 200)
	call("GET /v1/vocabulary", e.agent, "/v1/vocabulary", "", 200)
	call("GET /v1/labels", e.agent, "/v1/labels", "", 200)
	call("GET /v1/tickets", e.agent, "/v1/tickets", "", 200)

	call("POST /v1/tickets", e.agent, "/v1/tickets",
		`{"title":"Token store","body":"b","priority":1,"labels":["area:auth"],"meta":{"k":1}}`, 201)
	call("POST /v1/tickets", e.agent, "/v1/tickets", `{"title":"Login","depends_on":["T-1"],"links":[{"type":"relates","id":"T-1"}]}`, 201)
	call("GET /v1/vocabulary", e.agent, "/v1/vocabulary", "", 200)
	call("GET /v1/tickets", e.agent, "/v1/tickets?label=area:*&reporter=me&fields=all&limit=1", "", 200)
	call("GET /v1/tickets/{id}", e.agent, "/v1/tickets/T-2?fields=all", "", 200)
	call("GET /v1/tickets/{id}", e.agent, "/v1/tickets/T-2", "", 200)
	call("GET /v1/tickets/{id}", e.agent, "/v1/tickets/T-99", "", 404)

	call("POST /v1/claim", e.agent, "/v1/claim", `{"ttl":"10m","labels":["area:auth"]}`, 200)
	call("POST /v1/tickets/claim", e.agent, "/v1/tickets/claim", `{"ids":["T-1","T-2"]}`, 200) // T-1 is leased: why, nothing leased
	call("POST /v1/claim", e.agent, "/v1/claim", "", 200)                                      // nothing ready: ticket is null
	call("POST /v1/tickets/{id}/heartbeat", e.agent, "/v1/tickets/T-1/heartbeat", "", 200)
	// A heartbeat takes no length: an old client's ttl is an unknown field.
	if r := e.do(e.agent, "POST", "/v1/tickets/T-1/heartbeat", `{"ttl":600}`); r.code != 400 || !strings.Contains(r.raw, `unknown field \"ttl\"`) {
		t.Fatalf("heartbeat with a ttl: got %d %s, want 400 unknown field", r.code, r.raw)
	}
	// A release takes no body: a version guard is an unknown field, not ignored.
	if r := e.do(e.agent, "POST", "/v1/tickets/T-1/release", `{"if_version":1}`); r.code != 400 || !strings.Contains(r.raw, `unknown field \"if_version\"`) {
		t.Fatalf("release with if_version: got %d %s, want 400 unknown field", r.code, r.raw)
	}
	call("POST /v1/tickets/{id}/release", e.agent, "/v1/tickets/T-1/release", "", 200)
	call("PATCH /v1/tickets/{id}", e.agent, "/v1/tickets/T-1", `{"title":"Token store v2","add_labels":["type:feat"]}`, 200, "If-Match", "1")
	call("PATCH /v1/tickets/{id}", e.agent, "/v1/tickets/T-1", `{"title":"stale","if_version":1}`, 409)
	call("POST /v1/tickets/{id}/comments", e.agent, "/v1/tickets/T-1/comments", `{"body":"note"}`, 201)
	call("POST /v1/tickets/{id}/comments", e.agent, "/v1/tickets/T-1/comments", `{"body":"stage done","outcome":"passed"}`, 201)
	call("GET /v1/tickets/{id}/comments", e.agent, "/v1/tickets/T-1/comments", "", 200)
	call("GET /v1/tickets/{id}", e.agent, "/v1/tickets/T-1?fields=all,comments", "", 200)

	// Attachments: the request or success response is a file, not JSON.
	// raw validates what is JSON (results, errors) and checks the spec
	// declares the octet-stream side.
	raw := func(opKey, tok, path, body string, wantCode int) resp {
		t.Helper()
		method, tmpl, _ := strings.Cut(opKey, " ")
		o := spec["paths"].(map[string]any)[tmpl].(map[string]any)[strings.ToLower(method)].(map[string]any)
		if body != "" {
			rb, _ := o["requestBody"].(map[string]any)
			if c, _ := rb["content"].(map[string]any); c["application/octet-stream"] == nil {
				t.Fatalf("%s: sent a file but the spec has no octet-stream body", opKey)
			}
		}
		var b any
		if body != "" {
			b = body
		}
		r := e.do(tok, method, path, b)
		if r.code != wantCode {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, r.code, wantCode, r.raw)
		}
		res := o["responses"].(map[string]any)
		ro, ok := res[strconv.Itoa(r.code)].(map[string]any)
		if !ok {
			ro = v.resolve(res["default"].(map[string]any))
		}
		if s := jsonSchema(ro); s != nil {
			var x any
			if err := json.Unmarshal([]byte(r.raw), &x); err != nil {
				t.Fatalf("%s: response is not JSON: %s", opKey, r.raw)
			}
			if errs := v.check("response", s, x); errs != nil {
				t.Errorf("%s %d response %s:\n  %s", opKey, r.code, r.raw, strings.Join(errs, "\n  "))
			}
		} else if c, _ := ro["content"].(map[string]any); c["application/octet-stream"] == nil {
			t.Fatalf("%s: %d has no file in the spec", opKey, r.code)
		}
		covered[opKey] = true
		return r
	}
	raw("PUT /v1/tickets/{id}/attachments", e.agent, "/v1/tickets/T-1/attachments?name=notes.txt", "hello", 201)
	raw("PUT /v1/tickets/{id}/attachments", e.read, "/v1/tickets/T-1/attachments?name=notes.txt", "hello", 403)
	call("GET /v1/tickets/{id}", e.agent, "/v1/tickets/T-1?fields=attachments", "", 200)
	if r := raw("GET /v1/tickets/{id}/attachments/{attachment}", e.read, "/v1/tickets/T-1/attachments/1", "", 200); r.raw != "hello" {
		t.Fatalf("download = %q", r.raw)
	}
	raw("GET /v1/tickets/{id}/attachments/{attachment}", e.read, "/v1/tickets/T-1/attachments/9", "", 404)

	// Export: each JSON line validates against the item schema; CSV is
	// declared; errors are the usual JSON.
	{
		o := spec["paths"].(map[string]any)["/v1/export"].(map[string]any)["get"].(map[string]any)
		content := o["responses"].(map[string]any)["200"].(map[string]any)["content"].(map[string]any)
		if content["text/csv"] == nil {
			t.Fatal("GET /v1/export: the spec has no text/csv")
		}
		item, _ := content["application/x-ndjson"].(map[string]any)["x-item-schema"].(map[string]any)
		if item == nil {
			t.Fatal("GET /v1/export: the spec has no x-item-schema")
		}
		r := e.do(e.read, "GET", "/v1/export", nil)
		if r.code != 200 {
			t.Fatalf("GET /v1/export: %d %s", r.code, r.raw)
		}
		for l := range strings.Lines(r.raw) {
			var x any
			if err := json.Unmarshal([]byte(l), &x); err != nil {
				t.Fatalf("GET /v1/export: line is not JSON: %s", l)
			}
			if errs := v.check("export line", item, x); errs != nil {
				t.Errorf("GET /v1/export line %s:\n  %s", l, strings.Join(errs, "\n  "))
			}
		}
		call("GET /v1/export", e.read, "/v1/export?format=xml", "", 400)
	}
	agentActor, _ := e.svc.Ctl.Authenticate(e.agent)
	up := must(e.svc.UploadURL(t.Context(), agentActor, e.srv.URL, "T-1", "signed.txt", ""))
	raw("PUT /v1/signed/{token}", "", strings.TrimPrefix(up.URL, e.srv.URL), "signed", 201)
	raw("PUT /v1/signed/{token}", "", "/v1/signed/v1.bogus.sig", "x", 401)
	down := must(e.svc.DownloadURL(t.Context(), agentActor, e.srv.URL, "T-1", 2))
	if r := raw("GET /v1/signed/{token}", "", strings.TrimPrefix(down.URL, e.srv.URL), "", 200); r.raw != "signed" {
		t.Fatalf("signed download = %q", r.raw)
	}
	raw("GET /v1/signed/{token}", "", strings.TrimPrefix(up.URL, e.srv.URL), "", 401) // an upload URL can't download
	noBody(e.agent, "DELETE", "/v1/tickets/T-1/attachments/1", "x")
	call("DELETE /v1/tickets/{id}/attachments/{attachment}", e.read, "/v1/tickets/T-1/attachments/1", "", 403)
	call("DELETE /v1/tickets/{id}/attachments/{attachment}", e.agent, "/v1/tickets/T-1/attachments/1", "", 200)
	call("DELETE /v1/tickets/{id}/attachments/{attachment}", e.agent, "/v1/tickets/T-1/attachments/1", "", 404)

	call("POST /v1/tickets/{id}/advance", e.agent, "/v1/tickets/T-1/advance", "", 200)
	call("POST /v1/tickets/{id}/advance", e.agent, "/v1/tickets/T-1/advance", `{"to":"in_review","if_version":3}`, 200)
	call("POST /v1/tickets/{id}/advance", e.agent, "/v1/tickets/T-1/advance", `{"to":"shipping"}`, 400)
	call("POST /v1/tickets/{id}/complete", e.agent, "/v1/tickets/T-1/complete", `{"if_version":4}`, 200)
	call("POST /v1/tickets/claim", e.agent, "/v1/tickets/claim", `{"ids":["T-2"],"ttl":"10m"}`, 200)                   // T-2 unblocked: leased
	call("POST /v1/tickets/{id}/advance", e.agent, "/v1/tickets/T-2/advance", `{"to":"in_progress","hold":true}`, 200) // keeps the lease
	call("POST /v1/tickets/{id}/advance", e.agent, "/v1/tickets/T-1/advance", `{"to":"todo","hold":true}`, 400)        // T-1 is done, unleased
	call("GET /v1/tickets/{id}/history", e.agent, "/v1/tickets/T-1/history?limit=2", "", 200)

	call("POST /v1/batch", e.agent, "/v1/batch", `{"ops":[
		{"op":"create","ref":"$e","title":"Epic"},
		{"op":"create","ref":"$a","parent":"$e","title":"A"},
		{"op":"update","id":"$a","add_labels":["area:auth"],"priority":0},
		{"op":"comment","id":"$a","body":"hi","outcome":"passed"},
		{"op":"advance","id":"$a","to":"in_review"},
		{"op":"complete","id":"T-2"}]}`, 200)
	call("GET /v1/plan/{id}", e.agent, "/v1/plan/T-3", "", 200)
	call("GET /v1/stats", e.agent, "/v1/stats", "", 200)
	call("GET /v1/snapshot", e.agent, "/v1/snapshot", "", 200)
	// A passed outcome, so the Agent View's read has a pair (T-203).
	call("POST /v1/tickets/{id}/comments", e.agent, "/v1/tickets/T-2/comments", `{"body":"done","outcome":"passed"}`, 201)
	call("GET /v1/agents/passed", e.read, "/v1/agents/passed", "", 200)
	call("GET /v1/changes", e.agent, "/v1/changes?since=0&limit=50", "", 200)

	call("POST /v1/tickets", e.agent, "/v1/tickets", `{"title":"Oops"}`, 201)
	// Comment delete: the author (write) or an admin.
	r := call("POST /v1/tickets/{id}/comments", e.admin, "/v1/tickets/T-5/comments", `{"body":"admin's"}`, 201)
	cid := strconv.Itoa(int(r.body["comment"].(float64)))
	call("DELETE /v1/tickets/{id}/comments/{comment}", e.read, "/v1/tickets/T-5/comments/"+cid, "", 403)
	call("DELETE /v1/tickets/{id}/comments/{comment}", e.agent, "/v1/tickets/T-5/comments/"+cid, "", 403)
	noBody(e.admin, "DELETE", "/v1/tickets/T-5/comments/"+cid, "x")
	call("DELETE /v1/tickets/{id}/comments/{comment}", e.admin, "/v1/tickets/T-5/comments/"+cid, "", 200)
	r = call("POST /v1/tickets/{id}/comments", e.agent, "/v1/tickets/T-5/comments", `{"body":"typo"}`, 201)
	cid = strconv.Itoa(int(r.body["comment"].(float64)))
	call("DELETE /v1/tickets/{id}/comments/{comment}", e.agent, "/v1/tickets/T-5/comments/"+cid, "", 200)
	call("DELETE /v1/tickets/{id}/comments/{comment}", e.agent, "/v1/tickets/T-5/comments/"+cid, "", 404)
	call("DELETE /v1/tickets/{id}", e.agent, "/v1/tickets/T-5?if_version=1", "", 403)
	call("DELETE /v1/tickets/{id}", e.admin, "/v1/tickets/T-5", "", 400)
	call("DELETE /v1/tickets/{id}", e.admin, "/v1/tickets/T-3?if_version=1", "", 409) // has a child
	call("DELETE /v1/tickets/{id}", e.admin, "/v1/tickets/T-5?if_version=2", "", 409)
	// The guard goes in the query (or If-Match); in the body it is an unknown field.
	noBody(e.admin, "DELETE", "/v1/tickets/T-5", "if_version")
	call("DELETE /v1/tickets/{id}", e.admin, "/v1/tickets/T-5?if_version=1", "", 200)

	r = call("GET /v1/statuses", e.agent, "/v1/statuses", "", 200)
	sts, _ := json.Marshal(map[string]any{"statuses": r.body["statuses"]})
	call("PUT /v1/statuses", e.admin, "/v1/statuses", string(sts), 200)
	call("GET /v1/labels", e.agent, "/v1/labels", "", 200)
	call("POST /v1/labels", e.admin, "/v1/labels", `{"labels":["area:billing"]}`, 200)
	call("GET /v1/labels", e.read, "/v1/labels?in=area:*&in=kind*&not_in=area:billing", "", 200)
	call("GET /v1/labels", e.read, "/v1/labels?in=", "", 400)
	call("GET /v1/settings", e.agent, "/v1/settings", "", 200)
	call("PATCH /v1/settings", e.admin, "/v1/settings", `{"strict_labels":true}`, 200)
	call("PATCH /v1/settings", e.agent, "/v1/settings", `{"strict_labels":false}`, 403)

	// Minting and rotating take an SSO sign-in (T-169).
	ssoAdmin := append([]string{"Cookie", api.SessionCookie + "=" + e.sso("root", model.ScopeAdmin)}, same...)
	call("POST /v1/tokens", e.admin, "/v1/tokens", `{"principal":"bot","scope":"write"}`, 403)
	r = call("POST /v1/tokens", "", "/v1/tokens", `{"principal":"bot","scope":"write"}`, 201, ssoAdmin...)
	call("GET /v1/tokens", e.admin, "/v1/tokens", "", 200)
	tokID := r.body["info"].(map[string]any)["id"].(string)
	noBody(e.admin, "POST", "/v1/tokens/"+tokID+"/rotate", "x")
	call("POST /v1/tokens/{id}/rotate", e.admin, "/v1/tokens/"+tokID+"/rotate", "", 403)
	r = call("POST /v1/tokens/{id}/rotate", "", "/v1/tokens/"+tokID+"/rotate", "", 200, ssoAdmin...)
	call("POST /v1/tokens/{id}/rotate", "", "/v1/tokens/"+tokID+"/rotate", "", 404, ssoAdmin...)
	tokID = r.body["info"].(map[string]any)["id"].(string)
	noBody(e.admin, "DELETE", "/v1/tokens/"+tokID, "x")
	call("DELETE /v1/tokens/{id}", e.admin, "/v1/tokens/"+tokID, "", 204)

	// CI trust (T-133). No issuer is reachable here: the exchange's success
	// path is TestCITokenExchange's.
	r = call("POST /v1/ci/policies", e.admin, "/v1/ci/policies",
		`{"issuer":"https://gitlab.com","audience":"https://qt.test","subject":"project_path:acme/app:ref_type:branch:ref:main","scope":"write","principal":"gitlab-ci"}`, 201)
	policyID := r.body["id"].(string)
	call("POST /v1/ci/policies", e.admin, "/v1/ci/policies",
		`{"issuer":"https://gitlab.com","audience":"https://qt.test","subject":"*","scope":"write","principal":"gitlab-ci"}`, 400)
	call("GET /v1/ci/policies", e.admin, "/v1/ci/policies", "", 200)
	call("POST /v1/auth/ci/token", "", "/v1/auth/ci/token", `{"jwt":"not-a-jwt"}`, 401)
	noBody(e.admin, "DELETE", "/v1/ci/policies/"+policyID, "x")
	call("DELETE /v1/ci/policies/{id}", e.admin, "/v1/ci/policies/"+policyID, "", 204)
	call("DELETE /v1/ci/policies/{id}", e.admin, "/v1/ci/policies/"+policyID, "", 404)
	call("GET /v1/cli", "", "/v1/cli?os=plan9", "", 404)

	// People and sessions.
	call("GET /v1/auth/methods", "", "/v1/auth/methods", "", 200)
	call("GET /v1/identities", e.admin, "/v1/identities", "", 200)
	r = call("POST /v1/identities", e.admin, "/v1/identities", `{"email":"ann@example.com","principal":"ann","scope":"write"}`, 201)
	call("POST /v1/identities", e.admin, "/v1/identities", `{"email":"ann@example.com","principal":"ann2","scope":"write"}`, 400)
	call("GET /v1/identities", e.admin, "/v1/identities", "", 200)
	idnID := r.body["id"].(string)
	noBody(e.admin, "DELETE", "/v1/identities/"+idnID, "x")
	call("DELETE /v1/identities/{id}", e.admin, "/v1/identities/"+idnID, `{"transfer_to":"nobody"}`, 422)
	call("DELETE /v1/identities/{id}", e.admin, "/v1/identities/"+idnID, `{"transfer_to":"agent-1"}`, 204)
	call("DELETE /v1/identities/{id}", e.admin, "/v1/identities/"+idnID, "", 404)
	call("POST /v1/members", e.admin, "/v1/members", `{"principal":"ci-bot"}`, 204)
	call("GET /v1/people", e.read, "/v1/people", "", 200)
	call("GET /v1/people", e.read, "/v1/people?all=true", "", 200)
	call("DELETE /v1/members/{principal}", e.admin, "/v1/members/ci-bot", `{"transfer_to":"agent-1"}`, 200)
	call("DELETE /v1/members/{principal}", e.admin, "/v1/members/nobody", "", 404)
	// Outbound webhooks (T-101). The test server delivers nothing (no
	// hooks.Manager); internal/hooks covers delivery.
	call("GET /v1/hooks", e.admin, "/v1/hooks", "", 200)
	r = call("POST /v1/hooks", e.admin, "/v1/hooks", `{"url":"https://example.com/hook","filter":{"types":["ticket"],"project":"T"}}`, 201)
	hookID := r.body["id"].(string)
	if r.body["secret"] == "" || r.body["url"] != "https://example.com/hook" || r.body["dest"] != "https://example.com" {
		t.Fatalf("created hook: %s", r.raw)
	}
	call("POST /v1/hooks", e.admin, "/v1/hooks", `{"url":"ftp://example.com"}`, 400)
	if ch := e.do(e.read, "GET", "/v1/changes?since=0&limit=1000", nil); !strings.Contains(ch.raw, `"hook.created"`) ||
		strings.Contains(ch.raw, r.body["secret"].(string)) || strings.Contains(ch.raw, "example.com/hook") {
		t.Fatalf("the change feed must carry hook.created without its URL or secret: %s", ch.raw)
	}
	r = call("GET /v1/hooks", e.admin, "/v1/hooks", "", 200)
	if strings.Contains(r.raw, "secret") || strings.Contains(r.raw, "/hook\"") {
		t.Fatalf("hook list shows the URL or secret: %s", r.raw)
	}
	call("PATCH /v1/hooks/{id}", e.admin, "/v1/hooks/"+hookID, `{"enabled":false}`, 200)
	call("PATCH /v1/hooks/{id}", e.admin, "/v1/hooks/nope", `{"enabled":false}`, 404)
	call("POST /v1/hooks/{id}/reset", e.admin, "/v1/hooks/"+hookID+"/reset", "", 200)
	noBody(e.admin, "POST", "/v1/hooks/"+hookID+"/reset", "x")
	r = call("POST /v1/hooks/{id}/secret", e.admin, "/v1/hooks/"+hookID+"/secret", "", 200)
	if r.body["secret"] == "" {
		t.Fatalf("rotate: %s", r.raw)
	}
	noBody(e.admin, "DELETE", "/v1/hooks/"+hookID, "x")
	call("DELETE /v1/hooks/{id}", e.admin, "/v1/hooks/"+hookID, "", 204)
	call("DELETE /v1/hooks/{id}", e.admin, "/v1/hooks/"+hookID, "", 404)

	sess := e.signIn(t, e.read)
	r = call("GET /v1/sessions", e.admin, "/v1/sessions", "", 200, "Cookie", api.SessionCookie+"="+sess)
	if ss := r.body["sessions"].([]any); len(ss) == 0 || ss[0].(map[string]any)["current"] != true {
		t.Fatalf("sessions: %s", r.raw)
	}
	sessID := control.SessionID(sess)
	noBody(e.admin, "DELETE", "/v1/sessions/"+sessID, "x")
	call("DELETE /v1/sessions/{id}", e.admin, "/v1/sessions/"+sessID, "", 204)
	call("DELETE /v1/sessions/{id}", e.admin, "/v1/sessions/"+sessID, "", 404)
	r = call("GET /v1/audit", e.admin, "/v1/audit?action=session.revoked&limit=1", "", 200)
	if es := r.body["entries"].([]any); len(es) != 1 || es[0].(map[string]any)["target"] != sessID {
		t.Fatalf("audit: %s", r.raw)
	}
	call("GET /v1/audit", e.admin, "/v1/audit?since=yesterday", "", 400)

	// Device sign-in (needs OIDC configured; the rest of the test runs on
	// that server too).
	call("POST /v1/auth/device", "", "/v1/auth/device", `{"device":"ann@laptop"}`, 404)
	e.withOIDC()
	r = call("POST /v1/auth/device", "", "/v1/auth/device", `{"device":"ann@laptop","client":"qt-cli"}`, 200)
	devCode, userCode := r.body["device_code"].(string), r.body["user_code"].(string)
	poll := fmt.Sprintf(`{"device_code":%q}`, devCode)
	sess = e.sso("agent-1", model.ScopeWrite)
	cookie := []string{"Cookie", api.SessionCookie + "=" + sess}
	call("GET /v1/auth/device/{code}", "", "/v1/auth/device/"+userCode, "", 200, cookie...)
	call("POST /v1/auth/device/{code}/approve", "", "/v1/auth/device/"+userCode+"/approve", `{"scope":"write"}`, 204, append(cookie, same...)...)
	call("GET /v1/auth/device/{code}", "", "/v1/auth/device/"+userCode, "", 404, cookie...)
	call("POST /v1/auth/device/token", "", "/v1/auth/device/token", poll, 200)
	call("POST /v1/auth/device/token", "", "/v1/auth/device/token", poll, 400)
	r = call("POST /v1/auth/device", "", "/v1/auth/device", `{"device":"ann@desktop"}`, 200)
	userCode = r.body["user_code"].(string)
	noBody("", "POST", "/v1/auth/device/"+userCode+"/deny", "x", append(cookie, same...)...)
	call("POST /v1/auth/device/{code}/deny", "", "/v1/auth/device/"+userCode+"/deny", "", 204, append(cookie, same...)...)

	// MCP OAuth's approve page (the protocol endpoints are outside the spec).
	cl, err := e.svc.Ctl.RegisterOAuthClient("App", []string{appRedirect})
	if err != nil {
		t.Fatal(err)
	}
	q, _ := authz(cl.ID, appRedirect)
	call("GET /v1/oauth/authorize", "", "/v1/oauth/authorize?"+q, "", 200, cookie...)
	call("GET /v1/oauth/authorize", "", "/v1/oauth/authorize?"+first(authz("cc_nope", appRedirect)), "", 400, cookie...)
	call("POST /v1/oauth/authorize", "", "/v1/oauth/authorize", fmt.Sprintf(`{"request":%q,"approve":true,"access":"read"}`, q), 200, append(cookie, same...)...)

	// Projects. A second one makes project required on create.
	call("GET /v1/projects", e.read, "/v1/projects", "", 200)
	call("POST /v1/projects", e.agent, "/v1/projects", `{"prefix":"OPS","name":"Ops"}`, 403)
	call("POST /v1/projects", e.admin, "/v1/projects", `{"prefix":"ops","name":"Ops"}`, 201)
	call("POST /v1/projects", e.admin, "/v1/projects", `{"prefix":"OPS","name":"again"}`, 400)
	call("POST /v1/projects", e.admin, "/v1/projects", `{"prefix":"tmp","name":"Typo"}`, 201)
	call("POST /v1/tickets", e.agent, "/v1/tickets", `{"title":"where?"}`, 400)
	call("POST /v1/tickets", e.agent, "/v1/tickets", `{"project":"OPS","title":"Deploy","depends_on":["T-1"]}`, 201)
	call("GET /v1/tickets", e.read, "/v1/tickets?project=ops&fields=all", "", 200)
	call("GET /v1/tickets/{id}", e.read, "/v1/tickets/ops-1", "", 200)
	call("GET /v1/tickets/{id}", e.read, "/v1/tickets/1", "", 400) // bare id, several projects
	call("GET /v1/changes", e.read, "/v1/changes?since=0&project=OPS", "", 200)
	call("POST /v1/claim", e.agent, "/v1/claim", `{"project":"OPS"}`, 200)
	call("PATCH /v1/projects/{prefix}", e.admin, "/v1/projects/ops", `{"name":"Operations"}`, 200)
	call("PATCH /v1/projects/{prefix}", e.admin, "/v1/projects/OPS", `{"prefix":"OP"}`, 400) // has issued ids
	call("PATCH /v1/projects/{prefix}", e.admin, "/v1/projects/TMP", `{"prefix":"WEB"}`, 200)
	call("DELETE /v1/projects/{prefix}", e.admin, "/v1/projects/OPS", "", 409)
	noBody(e.admin, "DELETE", "/v1/projects/WEB", "x")
	call("DELETE /v1/projects/{prefix}", e.admin, "/v1/projects/WEB", "", 204)
	call("DELETE /v1/projects/{prefix}", e.admin, "/v1/projects/WEB", "", 400)
	call("GET /v1/snapshot", e.read, "/v1/snapshot", "", 200)

	// Streams have their own tests (TestSSEWatch, TestWebSocket*).
	covered["GET /v1/watch"], covered["GET /v1/ws"] = true, true
	var missing []string
	for p, ops := range spec["paths"].(map[string]any) {
		for m := range ops.(map[string]any) {
			if k := strings.ToUpper(m) + " " + p; !covered[k] {
				missing = append(missing, k)
			}
		}
	}
	sort.Strings(missing)
	if missing != nil {
		t.Errorf("documented operations not exercised: %v", missing)
	}
}

func jsonSchema(o map[string]any) map[string]any {
	c, _ := o["content"].(map[string]any)
	j, _ := c["application/json"].(map[string]any)
	s, _ := j["schema"].(map[string]any)
	return s
}

// validator checks JSON values against the subset of JSON Schema the
// generator emits.
type validator struct{ root map[string]any }

func (v *validator) resolve(s map[string]any) map[string]any {
	for {
		ref, ok := s["$ref"].(string)
		if !ok {
			return s
		}
		var cur any = v.root
		for _, p := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
			cur = cur.(map[string]any)[p]
		}
		s = cur.(map[string]any)
	}
}

func (v *validator) check(at string, s map[string]any, x any) []string {
	s = v.resolve(s)
	var errs []string
	fail := func(f string, a ...any) { errs = append(errs, at+": "+fmt.Sprintf(f, a...)) }

	if alts, ok := s["oneOf"].([]any); ok {
		n := 0
		for _, a := range alts {
			if v.check(at, a.(map[string]any), x) == nil {
				n++
			}
		}
		if n != 1 {
			fail("matches %d of oneOf, want 1 (value %v)", n, x)
		}
		return errs
	}
	if t, ok := s["type"]; ok {
		var types []string
		switch t := t.(type) {
		case string:
			types = []string{t}
		case []any:
			for _, e := range t {
				types = append(types, e.(string))
			}
		}
		if !slices.Contains(types, jsonType(x)) && !(jsonType(x) == "integer" && slices.Contains(types, "number")) {
			fail("is %s, want %v", jsonType(x), types)
			return errs
		}
	}
	if enum, ok := s["enum"].([]any); ok && !slices.Contains(enum, x) {
		fail("%v not in %v", x, enum)
	}
	if n, ok := x.(float64); ok {
		if m, ok := s["minimum"].(float64); ok && n < m {
			fail("%v < minimum %v", n, m)
		}
		if m, ok := s["maximum"].(float64); ok && n > m {
			fail("%v > maximum %v", n, m)
		}
	}
	switch x := x.(type) {
	case map[string]any:
		props, _ := s["properties"].(map[string]any)
		for _, r := range asStrings(s["required"]) {
			if _, ok := x[r]; !ok {
				fail("missing required %q", r)
			}
		}
		for k, val := range x {
			if ps, ok := props[k]; ok {
				errs = append(errs, v.check(at+"."+k, ps.(map[string]any), val)...)
				continue
			}
			switch ap := s["additionalProperties"].(type) {
			case bool:
				if !ap {
					fail("undocumented property %q", k)
				}
			case map[string]any:
				errs = append(errs, v.check(at+"."+k, ap, val)...)
			}
		}
	case []any:
		if items, ok := s["items"].(map[string]any); ok {
			for i, e := range x {
				errs = append(errs, v.check(fmt.Sprintf("%s[%d]", at, i), items, e)...)
			}
		}
	}
	return errs
}

func jsonType(x any) string {
	switch x := x.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case float64:
		if x == math.Trunc(x) {
			return "integer"
		}
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return "unknown"
}

func asStrings(v any) []string {
	var out []string
	vs, _ := v.([]any)
	for _, e := range vs {
		out = append(out, e.(string))
	}
	return out
}

// TestOpenAPIScopes checks the documented scope is the enforced one: every
// operation refuses tokens below its x-required-scope before doing anything.
func TestOpenAPIScopes(t *testing.T) {
	e := newEnv(t)
	var spec map[string]any
	if err := json.Unmarshal(api.OpenAPI(), &spec); err != nil {
		t.Fatal(err)
	}
	// Pinned independently of the route table: dropping Scope from one of
	// these routes must fail here, not just change the golden file.
	// /v1/tokens left this list on purpose (T-114): every scope manages its
	// own tokens, and the handlers keep everyone else's to admins
	// (TestTokenOwnership).
	admin := []string{
		"DELETE /v1/ci/policies/{id}", "DELETE /v1/hooks/{id}", "DELETE /v1/identities/{id}", "DELETE /v1/members/{principal}", "DELETE /v1/projects/{prefix}", "DELETE /v1/sessions/{id}", "DELETE /v1/tickets/{id}",
		"GET /v1/audit", "GET /v1/ci/policies", "GET /v1/hooks", "GET /v1/identities", "GET /v1/sessions", "PATCH /v1/hooks/{id}", "PATCH /v1/projects/{prefix}", "PATCH /v1/settings",
		"POST /v1/ci/policies", "POST /v1/hooks", "POST /v1/hooks/{id}/reset", "POST /v1/hooks/{id}/secret", "POST /v1/identities", "POST /v1/labels", "POST /v1/members", "POST /v1/projects", "PUT /v1/statuses",
	}
	// The only routes that take no authentication: sign-in bootstrap and
	// signed URLs (the URL is the authorisation). Widen on purpose.
	public := []string{
		"DELETE /v1/session", "GET /v1/auth/methods", "GET /v1/cli", "GET /v1/signed/{token}",
		"POST /v1/auth/ci/token", "POST /v1/auth/device", "POST /v1/auth/device/token", "POST /v1/session", "PUT /v1/signed/{token}",
	}
	// Every other mutating route needs write or admin, so a POST, PATCH,
	// PUT or DELETE that forgot Scope fails here. These run at read on purpose:
	//   - /v1/tokens: every scope manages (mints, rotates, revokes) its own tokens (T-114, T-165);
	//   - device approve/deny and oauth authorize: browser sessions only,
	//     enforced in the handler.
	readWrites := []string{
		"DELETE /v1/tokens/{id}", "POST /v1/auth/device/{code}/approve", "POST /v1/auth/device/{code}/deny",
		"POST /v1/oauth/authorize", "POST /v1/tokens", "POST /v1/tokens/{id}/rotate",
	}
	var gotAdmin, gotPublic, gotReadWrites []string
	below := map[string][]string{"write": {e.read}, "admin": {e.read, e.agent}}
	n := 0
	for p, ops := range spec["paths"].(map[string]any) {
		for m, o := range ops.(map[string]any) {
			op := strings.ToUpper(m) + " " + p
			if sec, ok := o.(map[string]any)["security"].([]any); ok && len(sec) == 0 {
				gotPublic = append(gotPublic, op)
				continue
			}
			need, _ := o.(map[string]any)["x-required-scope"].(string)
			if need == "admin" {
				gotAdmin = append(gotAdmin, op)
			}
			if need == "read" && op[:4] != "GET " {
				gotReadWrites = append(gotReadWrites, op)
			}
			for _, tok := range below[need] {
				path := strings.ReplaceAll(strings.ReplaceAll(p, "{id}", "T-1"), "{prefix}", "T")
				if r := e.do(tok, strings.ToUpper(m), path, "{}"); r.code != 403 || r.errCode() != "forbidden" {
					t.Errorf("%s %s with a lower scope than %s: %d %s", strings.ToUpper(m), p, need, r.code, r.raw)
				}
				n++
			}
		}
	}
	if sort.Strings(gotAdmin); !slices.Equal(gotAdmin, admin) {
		t.Errorf("admin-scoped operations = %v, want %v", gotAdmin, admin)
	}
	if sort.Strings(gotPublic); !slices.Equal(gotPublic, public) {
		t.Errorf("public (unauthenticated) operations = %v, want %v", gotPublic, public)
	}
	if sort.Strings(gotReadWrites); !slices.Equal(gotReadWrites, readWrites) {
		t.Errorf("mutating operations at read scope = %v, want %v (give a new one Scope: model.ScopeWrite)", gotReadWrites, readWrites)
	}
	if n < 20 {
		t.Fatalf("only %d scope checks ran", n)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
