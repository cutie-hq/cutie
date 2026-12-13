package api

import (
	"cmp"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/model"
)

// Device sign-in (T-115): the CLI starts a grant and polls; the person
// approves the user code at /device in the web UI, signed in. The control
// layer (control/device.go) holds the state.

// devicePage is the web UI's approval page.
const devicePage = "/device"

type deviceStartReq struct {
	Device string `json:"device" jsonschema:"the machine asking, as its user will recognise it, e.g. ann@laptop (1-48 bytes)"`
	Client string `json:"client,omitempty" jsonschema:"the program asking (1-15 bytes); default qt-cli"`
}

// DeviceAuthorization is a started device sign-in (RFC 8628 §3.2).
type DeviceAuthorization struct {
	DeviceCode              string `json:"device_code" jsonschema:"secret: poll POST /v1/auth/device/token with it"`
	UserCode                string `json:"user_code" jsonschema:"show it: the person enters it at verification_uri"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete" jsonschema:"verification_uri with the code filled in, to open in a browser"`
	Interval                int    `json:"interval" jsonschema:"seconds to wait between polls"`
	ExpiresIn               int    `json:"expires_in" jsonschema:"seconds until the codes expire"`
}

type deviceTokenReq struct {
	DeviceCode string `json:"device_code"`
}

type deviceApproveReq struct {
	Scope string `json:"scope,omitempty" enum:"read,write,admin" jsonschema:"the token's scope, at most your own; default write (or yours, if lower)"`
}

// clientIP is the address a request came from: behind a trusted proxy
// (qt serve --trusted-proxy), as the nearest proxy saw it (the last
// X-Forwarded-For hop, of the header's last line, since a proxy may add
// its own line rather than extend the client's: earlier hops are the
// client's to write); otherwise the connection's, since a client reaching
// us directly writes the whole header (T-213). It is shown to the person
// approving, to help spot a sign-in that isn't theirs.
func (s *Server) clientIP(r *http.Request) string {
	if xff := r.Header.Values("X-Forwarded-For"); s.TrustedProxy && len(xff) > 0 {
		hops := strings.Split(xff[len(xff)-1], ",")
		if ip := strings.TrimSpace(hops[len(hops)-1]); ip != "" {
			return ip
		}
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// origin is this server as the browser reaches it, derived like the OIDC
// redirect URL.
func origin(r *http.Request) string {
	if secure(r) {
		return "https://" + r.Host
	}
	return "http://" + r.Host
}

func (s *Server) startDevice(w http.ResponseWriter, r *http.Request) error {
	if s.oidc == nil {
		return model.NotFound("device sign-in is not configured on this server: it needs OIDC sign-in").
			WithHint("log in with a token instead: qt auth login --token-stdin")
	}
	var in deviceStartReq
	if err := decode(r, &in); err != nil {
		return err
	}
	ctl, err := s.ctl()
	if err != nil {
		return err
	}
	st, err := ctl.StartDevice(in.Device, cmp.Or(in.Client, "qt-cli"), s.clientIP(r))
	if err != nil {
		return err
	}
	uri := origin(r) + devicePage
	writeJSON(w, 200, DeviceAuthorization{
		DeviceCode: st.DeviceCode, UserCode: st.UserCode,
		VerificationURI: uri, VerificationURIComplete: uri + "?code=" + url.QueryEscape(st.UserCode),
		Interval: int(st.Interval / time.Second), ExpiresIn: int(st.ExpiresIn / time.Second),
	})
	return nil
}

func (s *Server) deviceToken(w http.ResponseWriter, r *http.Request) error {
	var in deviceTokenReq
	if err := decode(r, &in); err != nil {
		return err
	}
	ctl, err := s.ctl()
	if err != nil {
		return err
	}
	raw, info, err := ctl.PollDevice(in.DeviceCode)
	if err != nil {
		return err
	}
	writeJSON(w, 200, tokenCreated{Token: raw, Info: *info})
	return nil
}

func (s *Server) getDevice(w http.ResponseWriter, r *http.Request) error {
	ctl, err := s.ctl()
	if err != nil {
		return err
	}
	d, err := ctl.DeviceRequest(r.PathValue("code"))
	if err != nil {
		return err
	}
	writeJSON(w, 200, d)
	return nil
}

// errDeviceNeedsBrowser: approving or denying takes a signed-in browser
// (the session cookie, so same-origin is enforced), never a bearer token.
var errDeviceNeedsBrowser = model.Forbidden("device sign-ins are approved in the browser, signed in").WithHint("open the link qt auth login printed")

func viaCookie(r *http.Request) bool {
	v, _ := r.Context().Value(viaCookieKey).(bool)
	return v
}

func (s *Server) approveDevice(w http.ResponseWriter, r *http.Request) error {
	if !viaCookie(r) {
		return errDeviceNeedsBrowser
	}
	var in deviceApproveReq
	if err := decode(r, &in); err != nil {
		return err
	}
	// The poll mints for whoever approved: the same guard as minting.
	if _, err := s.mintOwner(r); err != nil {
		return err
	}
	a := actor(r)
	sc := min(model.ScopeWrite, a.Scope)
	if in.Scope != "" {
		var err error
		if sc, err = model.ParseScope(in.Scope); err != nil {
			return err
		}
		if !a.Can(sc) {
			return model.Forbidden("you are %s: a device sign-in can't get %s", a.Scope, sc).WithHint("choose at most your own scope")
		}
	}
	ctl, err := s.ctl()
	if err != nil {
		return err
	}
	if err := ctl.ApproveDevice(control.ByCredential(a.Name, credential(r)), a.Workspace, r.PathValue("code"), credential(r), sc); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) denyDevice(w http.ResponseWriter, r *http.Request) error {
	if !viaCookie(r) {
		return errDeviceNeedsBrowser
	}
	if err := decode(r, &struct{}{}); err != nil {
		return err
	}
	ctl, err := s.ctl()
	if err != nil {
		return err
	}
	if err := ctl.DenyDevice(r.PathValue("code")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
