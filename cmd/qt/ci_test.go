package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeExchange is a qt server's CI token exchange that accepts one JWT
// (and, when ws is set, only with that workspace).
func fakeExchange(t *testing.T, jwt, ws string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ JWT, Workspace string }
		json.NewDecoder(r.Body).Decode(&in)
		if r.URL.Path != "/v1/auth/ci/token" || in.JWT != jwt || in.Workspace != ws {
			w.WriteHeader(401)
			w.Write([]byte(`{"error":{"code":"unauthorized","message":"CI token refused: no policy matches subject","hint":"x"}}`))
			return
		}
		w.WriteHeader(201)
		w.Write([]byte(`{"token":"cutie_fromci","principal":"gitlab-ci","scope":"write","expires_at":"2030-01-01T00:00:00Z"}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func ciTestEnv(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, k := range []string{"CUTIE_TOKEN", "CUTIE_ID_TOKEN", "ACTIONS_ID_TOKEN_REQUEST_URL", "ACTIONS_ID_TOKEN_REQUEST_TOKEN", "CUTIE_AUDIENCE", "CUTIE_WORKSPACE", "CUTIE_DB"} {
		t.Setenv(k, "")
	}
}

// GitLab: CUTIE_URL plus the job's id_tokens CUTIE_ID_TOKEN, no CUTIE_TOKEN.
func TestCIExchangeGitLab(t *testing.T) {
	ciTestEnv(t)
	srv := fakeExchange(t, "gitlab-jwt", "acme")
	t.Setenv("CUTIE_URL", srv.URL)
	t.Setenv("CUTIE_ID_TOKEN", "gitlab-jwt")
	t.Setenv("CUTIE_WORKSPACE", "acme")
	tg, err := resolveTarget()
	if err != nil {
		t.Fatal(err)
	}
	if tg.token != "cutie_fromci" || !strings.Contains(tg.via, "CI identity (CUTIE_ID_TOKEN)") {
		t.Fatalf("target: token %q via %q", tg.token, tg.via)
	}
	// A refused exchange is an error naming it, not "not logged in".
	t.Setenv("CUTIE_ID_TOKEN", "other-jwt")
	if _, err := resolveTarget(); err == nil || !strings.Contains(err.Error(), "no policy matches subject") {
		t.Fatalf("refused exchange: %v", err)
	}
	// CUTIE_TOKEN wins: no exchange.
	t.Setenv("CUTIE_TOKEN", "cutie_stored")
	if tg, err := resolveTarget(); err != nil || tg.token != "cutie_stored" {
		t.Fatalf("CUTIE_TOKEN: %+v %v", tg, err)
	}
}

// GitHub Actions: qt asks the runner's request endpoint for a token with
// the server's origin as audience.
func TestCIExchangeGitHub(t *testing.T) {
	ciTestEnv(t)
	srv := fakeExchange(t, "github-jwt", "")
	var gotAud, gotAuth string
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAud, gotAuth = r.URL.Query().Get("audience"), r.Header.Get("Authorization")
		if r.URL.Query().Get("api-version") != "2.0" {
			w.WriteHeader(400)
			return
		}
		w.Write([]byte(`{"value":"github-jwt"}`))
	}))
	t.Cleanup(gh.Close)
	t.Setenv("CUTIE_URL", srv.URL+"/")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", gh.URL+"/token?api-version=2.0")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "runner-secret")
	tg, err := resolveTarget()
	if err != nil {
		t.Fatal(err)
	}
	if tg.token != "cutie_fromci" || gotAud != srv.URL || gotAuth != "Bearer runner-secret" {
		t.Fatalf("token %q, audience %q, auth %q", tg.token, gotAud, gotAuth)
	}
	t.Setenv("CUTIE_AUDIENCE", "https://custom.test")
	resolveTarget()
	if gotAud != "https://custom.test" {
		t.Fatalf("CUTIE_AUDIENCE: audience %q", gotAud)
	}
}
