package api_test

import (
	"strconv"
	"testing"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/model"
)

// An admin reads who minted, revoked and removed what, through the
// credential they used; nobody else reads the log.
func TestAuditLog(t *testing.T) {
	e := newEnv(t)
	sess := e.sso("boss", model.ScopeAdmin)
	cookie := []string{"Cookie", api.SessionCookie + "=" + sess, "Sec-Fetch-Site", "same-origin"}
	r := e.do("", "POST", "/v1/tokens", map[string]string{"principal": "ann", "scope": "write", "name": "laptop"}, cookie...)
	if r.code != 201 {
		t.Fatalf("mint: %d %s", r.code, r.raw)
	}
	tokID := r.body["info"].(map[string]any)["id"].(string)
	if r := e.do("", "DELETE", "/v1/tokens/"+tokID, nil, cookie...); r.code != 204 {
		t.Fatalf("revoke: %d %s", r.code, r.raw)
	}
	e.mint("bot", "write")
	if r := e.do(e.admin, "DELETE", "/v1/members/bot", nil); r.code != 200 {
		t.Fatalf("remove: %d %s", r.code, r.raw)
	}

	entries := func(q string) ([]map[string]any, float64) {
		t.Helper()
		r := e.do(e.admin, "GET", "/v1/audit?"+q, nil)
		if r.code != 200 {
			t.Fatalf("audit %s: %d %s", q, r.code, r.raw)
		}
		var out []map[string]any
		for _, x := range r.body["entries"].([]any) {
			out = append(out, x.(map[string]any))
		}
		next, _ := r.body["next_cursor"].(float64)
		return out, next
	}
	viaSession := control.ByCredential("boss", sess).Via
	es, _ := entries("actor=boss&action=token.minted,token.revoked")
	if len(es) != 2 || es[0]["action"] != "token.revoked" || es[1]["action"] != "token.minted" ||
		es[0]["target"] != tokID || es[1]["target"] != tokID || es[0]["via"] != viaSession || es[1]["via"] != viaSession ||
		es[1]["detail"].(map[string]any)["name"] != "laptop" {
		t.Fatalf("mint and revoke: %+v", es)
	}
	es, _ = entries("action=member.removed")
	if len(es) != 1 || es[0]["target"] != "bot" || es[0]["via"] != control.ByCredential("", e.admin).Via {
		t.Fatalf("removal: %+v", es)
	}

	// Paging walks every entry once, newest first.
	all, _ := entries("limit=500")
	var paged []any
	q := "limit=2"
	for range len(all) {
		page, next := entries(q)
		for _, x := range page {
			paged = append(paged, x["seq"])
		}
		if next == 0 {
			break
		}
		q = "limit=2&cursor=" + strconv.Itoa(int(next))
	}
	if len(paged) != len(all) || len(all) < 4 {
		t.Fatalf("paged %d of %d entries", len(paged), len(all))
	}
	for i := 1; i < len(paged); i++ {
		if paged[i].(float64) >= paged[i-1].(float64) {
			t.Fatalf("not newest first: %v", paged)
		}
	}

	for _, tok := range []string{e.read, e.agent} {
		if r := e.do(tok, "GET", "/v1/audit", nil); r.code != 403 || r.errCode() != model.CodeForbidden {
			t.Fatalf("non-admin: %d %s", r.code, r.raw)
		}
	}
	if r := e.do(e.admin, "GET", "/v1/audit?limit=501", nil); r.code != 400 {
		t.Fatalf("limit 501: %d %s", r.code, r.raw)
	}
	// A misspelt action is refused, not an empty log.
	if r := e.do(e.admin, "GET", "/v1/audit?action=token.mint", nil); r.code != 400 || r.errCode() != model.CodeInvalid {
		t.Fatalf("unknown action: %d %s", r.code, r.raw)
	}
}
