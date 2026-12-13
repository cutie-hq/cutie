package ui

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: %d", path, rec.Code)
	}
	return rec
}

// The SPA's pages carry the build's CSP as a header, plus frame-ancestors;
// assets carry none (T-214).
func TestCSP(t *testing.T) {
	dist := fstest.MapFS{
		"index.html":            {Data: []byte(`<head><meta http-equiv="content-security-policy" content="default-src 'self'; script-src 'self' 'sha256-abc='"></head>`)},
		"_app/immutable/app.js": {Data: []byte(`1`)},
	}
	h := handler(dist, true)
	want := "default-src 'self'; script-src 'self' 'sha256-abc='; frame-ancestors 'none'"
	for _, p := range []string{"/", "/board", "/tickets/T-1", "/index.html"} {
		if got := get(t, h, p).Header().Get("Content-Security-Policy"); got != want {
			t.Errorf("%s: CSP %q, want %q", p, got, want)
		}
	}
	if got := get(t, h, "/_app/immutable/app.js").Header().Get("Content-Security-Policy"); got != "" {
		t.Errorf("asset: CSP %q, want none", got)
	}

	// A build without kit.csp: only frame-ancestors, never a policy that blocks its scripts.
	bare := handler(fstest.MapFS{"index.html": {Data: []byte(`<script>boot()</script>`)}}, true)
	if got := get(t, bare, "/board").Header().Get("Content-Security-Policy"); got != "frame-ancestors 'none'" {
		t.Errorf("no meta: CSP %q", got)
	}
}
