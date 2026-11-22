package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/brendanstennett/quick-ticket/internal/api"
	"github.com/brendanstennett/quick-ticket/internal/client"
	"github.com/brendanstennett/quick-ticket/internal/model"
)

// errNoDeviceLogin: the server offers no device sign-in (it has no OIDC,
// or predates it), so a token must be pasted instead.
var errNoDeviceLogin = errors.New("this server has no browser sign-in (it needs OIDC)")

// deviceLogin signs in through the browser (T-115): it starts a device
// sign-in at srvURL for clientName (e.g. qt-cli), prints the link and code
// to out, opens the link when browser is set and this machine can, and
// polls until the person approves it signed in to the web UI. It returns
// the new token, which acts as and is owned by them. errNoDeviceLogin
// means fall back to a pasted token.
func deviceLogin(ctx context.Context, out io.Writer, srvURL, clientName string, browser bool) (string, error) {
	c := client.New(srvURL, "")
	var da api.DeviceAuthorization
	err := c.Do(ctx, "POST", "/v1/auth/device", map[string]string{"device": deviceName(), "client": clientName}, &da)
	if client.Code(err) == model.CodeNotFound {
		return "", errNoDeviceLogin
	}
	if err != nil {
		return "", fmt.Errorf("starting a browser sign-in at %s: %w", srvURL, err)
	}
	fmt.Fprintf(out, "Open %s and enter %s\n", da.VerificationURI, da.UserCode)
	if browser && onServer(da.VerificationURIComplete, srvURL) && openBrowser(da.VerificationURIComplete) == nil {
		fmt.Fprintf(out, "(opened in your browser: check it shows %s)\n", da.UserCode)
	}
	fmt.Fprintln(out, "Waiting for approval...")
	interval := time.Duration(da.Interval) * time.Second // the server's, raised by slow_down
	wait, down := interval, false
	deadline := time.Now().Add(time.Duration(da.ExpiresIn) * time.Second)
	for {
		if time.Now().Add(wait).After(deadline) {
			return "", errors.New("the code expired before it was approved: run qt auth login again")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(wait):
		}
		var tc struct {
			Token string `json:"token"`
		}
		err := c.Do(ctx, "POST", "/v1/auth/device/token", map[string]string{"device_code": da.DeviceCode}, &tc)
		var ae *client.Error
		if err != nil && ctx.Err() == nil && (!errors.As(err, &ae) || ae.Status >= 500) {
			// No answer, or a failing one (a restart, a deploy, a network
			// blip): the sign-in is still pending on the server, so back
			// off and keep polling until the code expires (RFC 8628 §3.5).
			if !down {
				fmt.Fprintf(out, "The server isn't answering (%v); still waiting...\n", err)
			}
			wait, down = max(interval, min(2*wait, 30*time.Second)), true
			continue
		}
		wait, down = interval, false
		switch client.Code(err) {
		case "":
			if err != nil {
				return "", err
			}
			return tc.Token, nil
		case model.CodeAuthPending:
		case model.CodeSlowDown:
			interval += 5 * time.Second
			wait = interval
		default:
			return "", err
		}
	}
}

// onServer reports whether link is an http(s) URL on srvURL's host: the
// only kind of link from the server qt hands to the OS opener, which would
// also launch file: or custom-scheme URLs.
func onServer(link, srvURL string) bool {
	u, err := url.Parse(link)
	s, serr := url.Parse(srvURL)
	return err == nil && serr == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host == s.Host
}

// deviceName names this machine for the approval page and the token:
// user@host, as its owner will recognise it.
func deviceName() string {
	who := os.Getenv("USER")
	if u, err := user.Current(); err == nil && u.Username != "" {
		who = u.Username
		if i := strings.LastIndexByte(who, '\\'); i >= 0 { // DOMAIN\user
			who = who[i+1:]
		}
	}
	host, _ := os.Hostname()
	host, _, _ = strings.Cut(host, ".")
	name := cmp.Or(who, "someone") + "@" + cmp.Or(host, "unknown")
	for len(name) > 48 { // the server's limit; cut on a rune boundary
		_, n := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-n]
	}
	return name
}

// openBrowser opens url in the user's browser when this machine has one
// to show (a desktop session); an error means print the link only. A var
// so tests never open one.
var openBrowser = func(url string) error {
	var cmd *exec.Cmd
	switch {
	case runtime.GOOS == "darwin":
		cmd = exec.Command("open", url)
	case runtime.GOOS == "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "":
		cmd = exec.Command("xdg-open", url)
	default:
		return errors.New("no desktop session")
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() // reap it; the opener exits once the browser has the URL
	return nil
}
