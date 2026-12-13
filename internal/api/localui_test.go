package api_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cutie-hq/cutie/internal/api"
)

// qt ui's guard (T-199): the Host check, the key exchanged for a cookie,
// the cookie on everything else, then same origin on unsafe methods and
// the WebSocket upgrade. Each refusal never reaches the handler behind it.
func TestLocalUIGuard(t *testing.T) {
	const key, port = "s3cret", 4321
	hosts := []string{"127.0.0.1:4321", "localhost:4321"}
	reached := 0
	h := api.LocalUIGuard(key, port, hosts, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached++
		w.WriteHeader(200)
	}))
	cookie := &http.Cookie{Name: api.UICookie(port), Value: key}
	type req struct {
		name, method, path, host string
		cookie                   *http.Cookie
		hdr                      []string
		code                     int
	}
	do := func(c req) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(c.method, c.path, nil)
		r.Host = c.host
		if c.cookie != nil {
			r.AddCookie(c.cookie)
		}
		for i := 0; i < len(c.hdr); i += 2 {
			r.Header.Set(c.hdr[i], c.hdr[i+1])
		}
		w := httptest.NewRecorder()
		before := reached
		h.ServeHTTP(w, r)
		if w.Code != c.code {
			t.Fatalf("%s: %d, want %d: %s", c.name, w.Code, c.code, w.Body)
		}
		if passed := reached > before; passed != (c.code == 200) {
			t.Fatalf("%s: reached the handler: %v", c.name, passed)
		}
		return w
	}

	// The key, once, sets the cookie and strips itself from the URL.
	w := do(req{name: "key", method: "GET", path: "/agents?key=s3cret&x=1", host: "127.0.0.1:4321", code: 303})
	if loc := w.Header().Get("Location"); loc != "/agents?x=1" {
		t.Fatalf("redirect: %q", loc)
	}
	set := w.Result().Cookies()
	if len(set) != 1 || set[0].Name != "cutie_ui_4321" || set[0].Value != key || !set[0].HttpOnly || set[0].SameSite != http.SameSiteStrictMode || set[0].Path != "/" {
		t.Fatalf("cookie: %+v", set)
	}

	// The redirect stays on this site.
	if loc := do(req{name: "key, path //", method: "GET", path: "//evil.example/x?key=s3cret", host: "127.0.0.1:4321", code: 303}).Header().Get("Location"); loc != "/evil.example/x" {
		t.Fatalf("redirect: %q", loc)
	}

	ws := []string{"Upgrade", "websocket", "Connection", "Upgrade"}
	for _, c := range []req{
		{name: "page", method: "GET", path: "/board", host: "127.0.0.1:4321", cookie: cookie, code: 200},
		{name: "api", method: "GET", path: "/v1/me", host: "localhost:4321", cookie: cookie, code: 200},
		{name: "same-origin write", method: "POST", path: "/v1/tickets", host: "127.0.0.1:4321", cookie: cookie, hdr: []string{"Sec-Fetch-Site", "same-origin"}, code: 200},
		{name: "same-origin ws", method: "GET", path: "/v1/ws", host: "127.0.0.1:4321", cookie: cookie, hdr: append([]string{"Origin", "http://127.0.0.1:4321"}, ws...), code: 200},

		{name: "wrong key", method: "GET", path: "/?key=nope", host: "127.0.0.1:4321", code: 403},
		{name: "key on the API", method: "GET", path: "/v1/me?key=s3cret", host: "127.0.0.1:4321", code: 401},
		{name: "no cookie: page", method: "GET", path: "/", host: "127.0.0.1:4321", code: 401},
		{name: "no cookie: api", method: "GET", path: "/v1/me", host: "127.0.0.1:4321", code: 401},
		{name: "no cookie: ws", method: "GET", path: "/v1/ws", host: "127.0.0.1:4321", hdr: append([]string{"Origin", "http://127.0.0.1:4321"}, ws...), code: 401},
		{name: "wrong cookie", method: "GET", path: "/v1/me", host: "127.0.0.1:4321", cookie: &http.Cookie{Name: "cutie_ui_4321", Value: "nope"}, code: 401},
		{name: "another port's cookie", method: "GET", path: "/v1/me", host: "127.0.0.1:4321", cookie: &http.Cookie{Name: "cutie_ui_8080", Value: key}, code: 401},
		{name: "rebound host", method: "GET", path: "/v1/me", host: "evil.example:4321", cookie: cookie, code: 403},
		{name: "rebound host with the key", method: "GET", path: "/?key=s3cret", host: "evil.example:4321", code: 403},
		{name: "other port", method: "GET", path: "/v1/me", host: "127.0.0.1:8080", cookie: cookie, code: 403},
		{name: "cross-site write", method: "POST", path: "/v1/tickets", host: "127.0.0.1:4321", cookie: cookie, hdr: []string{"Sec-Fetch-Site", "cross-site"}, code: 403},
		{name: "write with no origin", method: "DELETE", path: "/v1/tickets/T-1", host: "127.0.0.1:4321", cookie: cookie, code: 403},
		{name: "cross-origin ws", method: "GET", path: "/v1/ws", host: "127.0.0.1:4321", cookie: cookie, hdr: append([]string{"Origin", "http://evil.example"}, ws...), code: 403},
		{name: "ws with no origin", method: "GET", path: "/v1/ws", host: "127.0.0.1:4321", cookie: cookie, hdr: ws, code: 403},
	} {
		w := do(c)
		api := strings.HasPrefix(c.path, "/v1")
		if ct := w.Header().Get("Content-Type"); c.code >= 400 && api != strings.HasPrefix(ct, "application/json") {
			t.Fatalf("%s: content type %q", c.name, ct)
		}
	}
}
