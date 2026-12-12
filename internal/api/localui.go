package api

import (
	"crypto/subtle"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/cutie-hq/cutie/internal/model"
)

// UICookie is the cookie LocalUIGuard sets for `qt ui` on port. The port is
// in the name because browsers don't scope cookies by port: another server
// on 127.0.0.1 (a `qt serve`, a second `qt ui`) would otherwise overwrite it.
func UICookie(port int) string { return "cutie_ui_" + strconv.Itoa(port) }

const uiRefused = `<!doctype html><meta charset="utf-8"><title>cutie</title>
<p style="font:14px system-ui;margin:2rem">Open the link <code>qt ui</code> printed, with its key. A new <code>qt ui</code> prints a new one.</p>`

var errNoUIKey = model.Errf(model.CodeUnauthorized, "this browser has no key for qt ui").WithHint("open the URL qt ui printed")

// LocalUIGuard guards `qt ui`, the loopback server that serves the web UI
// and proxies the API to a local board's daemon (T-199). Behind it nothing
// checks who is calling, so it admits a request only when:
//
//   - its Host is one of hosts, the names of the address qt ui bound
//     (127.0.0.1:port and localhost:port by default): DNS rebinding sends
//     the attacker's host name;
//   - it carries the cookie that opening the printed ?key= URL sets: a GET
//     outside /v1 with the right key sets it and redirects to the URL
//     without the key;
//   - an unsafe method or a WebSocket upgrade comes from the same origin
//     (sameOrigin), as cookie-authenticated requests must on a server.
//
// key lives only in the qt ui process; it is valid until that process ends.
// port names the cookie (UICookie).
func LocalUIGuard(key string, port int, hosts []string, next http.Handler) http.Handler {
	cookie := UICookie(port)
	match := func(s string) bool { return subtle.ConstantTimeCompare([]byte(s), []byte(key)) == 1 }
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		isAPI := r.URL.Path == "/v1" || strings.HasPrefix(r.URL.Path, "/v1/")
		refuse := func(code int, err error) {
			if isAPI {
				writeErr(w, err)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(code)
			_, _ = w.Write([]byte(uiRefused))
		}
		if !slices.Contains(hosts, strings.ToLower(r.Host)) {
			refuse(http.StatusForbidden, model.Forbidden("host %q refused", r.Host).WithHint("open the URL qt ui printed"))
			return
		}
		q := r.URL.Query()
		if !isAPI && q.Has("key") && safeMethod(r.Method) {
			if !match(q.Get("key")) {
				refuse(http.StatusForbidden, nil)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: cookie, Value: key, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			q.Del("key")
			// One leading slash: "//host" would send the browser off-site.
			u := url.URL{Path: "/" + strings.TrimLeft(r.URL.Path, "/"), RawQuery: q.Encode()}
			http.Redirect(w, r, u.RequestURI(), http.StatusSeeOther)
			return
		}
		if c, err := r.Cookie(cookie); err != nil || !match(c.Value) {
			refuse(http.StatusUnauthorized, errNoUIKey)
			return
		}
		upgrade := strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
		if (upgrade || !safeMethod(r.Method)) && !sameOrigin(r) {
			refuse(http.StatusForbidden, errCrossSite)
			return
		}
		next.ServeHTTP(w, r)
	})
}
