package main

// qt ui: the web UI for a local board (T-199). A foreground process serves
// the embedded UI on TCP and proxies /v1 to the board's daemon socket,
// behind api.LocalUIGuard (a key exchanged for a cookie, the Host check,
// same origin). The daemon and its LocalHandler never get a TCP listener:
// this process holds the only one, and only proxies.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/ui"
)

func uiCmd() *cobra.Command {
	var addr string
	var noOpen bool
	cmd := &cobra.Command{
		Use:   "ui",
		Short: "Open a local board's web UI in the browser (serves it until Ctrl-C)",
		Long: `Serves the web UI for this repo's local board (qt init) and opens it in the
browser. It listens on 127.0.0.1 on a free port (--addr to choose) and prints a
URL with a key: opening it gives that browser the board, as admin, acting as
--as (CUTIE_AS, default $USER). The key lasts until qt ui stops.

A server's board has its own web UI at the server's URL; qt ui is for local
boards only. An --addr that isn't loopback puts the board on the network,
unencrypted: qt ui warns before it serves.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !tgt.local {
				return fmt.Errorf("this repo uses a server (%s): open that URL in a browser; qt ui serves a local board (qt init)", tgt.url)
			}
			return runUI(cmd.Context(), tgt.db, tgt.as, addr, !noOpen)
		},
	}
	// No env default: a hosted server's CUTIE_ADDR must not put a local
	// board on the network.
	cmd.Flags().StringVar(&addr, "addr", "127.0.0.1:0", "listen address, host:port (port 0: a free one); anything but loopback reaches the network, unencrypted")
	cmd.Flags().BoolVar(&noOpen, "no-open", false, "print the URL without opening a browser")
	return cmd
}

// runUI serves the board's UI until a signal or ctx ends it.
func runUI(ctx context.Context, db, as, addr string, open bool) error {
	u, err := startUI(db, as, addr, os.Stdout, os.Stderr)
	if err != nil {
		return err
	}
	if open {
		_ = openBrowser(u.url) // no desktop session: the printed URL will do
	}
	sig, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case <-sig.Done():
	case err := <-u.done:
		return err
	}
	return u.close()
}

// uiServer is a running qt ui.
type uiServer struct {
	ln   net.Listener
	url  string // the URL with the key for this machine, as printed
	hs   *http.Server
	done chan error
}

// startUI listens on addr, prints the warning (off loopback) to stderr and
// the URL to stdout, and serves.
func startUI(db, as, addr string, stdout, stderr io.Writer) (*uiServer, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	key := base64.RawURLEncoding.EncodeToString(b)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("qt ui --addr %s: %w", addr, err)
	}
	bound := ln.Addr().(*net.TCPAddr)
	hosts, shown := uiHosts(addr, bound)
	mux := http.NewServeMux()
	proxy := uiProxy(db, as)
	mux.Handle("/v1", proxy)
	mux.Handle("/v1/", proxy)
	mux.Handle("/", ui.Handler())
	u := &uiServer{ln: ln, done: make(chan error, 1),
		hs: &http.Server{Handler: api.LocalUIGuard(key, bound.Port, hosts, mux), ReadHeaderTimeout: 10 * time.Second}}
	link := func(host string) string { return "http://" + host + "/?key=" + key }
	if !bound.IP.IsLoopback() {
		fmt.Fprint(stderr, uiWarning(ln.Addr().String()))
	}
	fmt.Fprintf(stdout, "cutie: serving the board in %s at\n\n", filepath.Dir(db))
	for _, h := range shown {
		fmt.Fprintf(stdout, "  %s\n", link(h))
	}
	fmt.Fprintln(stdout)
	if bound.IP.IsUnspecified() {
		u.url = link(net.JoinHostPort("127.0.0.1", strconv.Itoa(bound.Port)))
		fmt.Fprintf(stdout, "On this machine: %s\n", u.url)
	} else {
		u.url = link(shown[0])
	}
	fmt.Fprintln(stdout, "Ctrl-C stops it.")
	go func() {
		if err := u.hs.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			u.done <- err
		}
	}()
	return u, nil
}

func (u *uiServer) close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return u.hs.Shutdown(ctx)
}

// uiHosts is what the Host header may be for a qt ui bound at bound (asked
// for as addr), and the hosts to print URLs for. A specific address is
// itself, plus localhost when it is loopback, plus the name given in addr.
// A wildcard (0.0.0.0, [::]) is every address of this machine's interfaces,
// its hostname and localhost; the URLs show every non-loopback,
// non-link-local IPv4 address (else every such IPv6 one, else the
// hostname): which one another machine can reach is not ours to guess.
func uiHosts(addr string, bound *net.TCPAddr) (hosts, shown []string) {
	port := strconv.Itoa(bound.Port)
	hp := func(h string) string { return strings.ToLower(net.JoinHostPort(h, port)) }
	if !bound.IP.IsUnspecified() {
		shown = []string{hp(bound.IP.String())}
		hosts = append(hosts, shown[0])
		if bound.IP.IsLoopback() {
			hosts = append(hosts, hp("localhost"))
		}
	} else {
		var v6 []string
		if as, err := net.InterfaceAddrs(); err == nil {
			for _, a := range as {
				n, ok := a.(*net.IPNet)
				if !ok {
					continue
				}
				hosts = append(hosts, hp(n.IP.String()))
				switch {
				case n.IP.IsLoopback() || n.IP.IsLinkLocalUnicast():
				case n.IP.To4() != nil:
					shown = append(shown, hp(n.IP.String()))
				default:
					v6 = append(v6, hp(n.IP.String()))
				}
			}
		}
		hosts = append(hosts, hp("localhost"))
		name, _ := os.Hostname()
		if name != "" {
			hosts = append(hosts, hp(name))
		}
		if len(shown) == 0 {
			shown = v6
		}
		if len(shown) == 0 && name != "" {
			shown = []string{hp(name)}
		}
	}
	if h, _, err := net.SplitHostPort(addr); err == nil && h != "" && net.ParseIP(h) == nil {
		hosts = append(hosts, hp(h))
	}
	return hosts, shown
}

// uiWarning is the banner qt ui prints before serving off loopback.
func uiWarning(addr string) string {
	bar := strings.Repeat("!", 78)
	lines := []string{
		"",
		"WARNING: qt ui is listening on " + addr + ", NOT on loopback.",
		"",
		"  * This board is reachable from the network.",
		"  * Anyone with the URL's key gets ADMIN on it: they can read, change",
		"    and delete every ticket, as you.",
		"  * Traffic is NOT encrypted (plain HTTP): the key and the cookie",
		"    travel in clear, so anyone on the network path can take them.",
		"",
		"Stop it now (Ctrl-C) unless you mean this. The default, --addr",
		"127.0.0.1:0, keeps the board on this machine.",
		"",
	}
	var b strings.Builder
	b.WriteString("\n" + bar + "\n" + bar + "\n")
	for _, l := range lines {
		b.WriteString("!!  " + l + "\n")
	}
	b.WriteString(bar + "\n" + bar + "\n\n")
	return b.String()
}

// uiProxy forwards the API to db's daemon as actor as. The browser's
// credentials and any X-Cutie-As it sends never reach the daemon. A failed
// dial (the daemon idled out while no tab was open) starts it again.
func uiProxy(db, as string) http.Handler {
	sock := sockPath(db)
	dial := func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", sock)
	}
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		c, err := dial(ctx)
		if err == nil {
			return c, nil
		}
		if err := ensureDaemon(db, false, false); err != nil {
			return nil, err
		}
		return dial(ctx)
	}, ExpectContinueTimeout: time.Second}
	return &httputil.ReverseProxy{
		Transport: tr,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(&url.URL{Scheme: "http", Host: "qt"})
			h := pr.Out.Header
			h.Del("Cookie")
			h.Del("Authorization")
			h.Set(api.AsHeader, as)
			// The daemon refuses an upload over the limit from its length
			// alone, without reading it: wait for that answer before sending
			// the body, or writing on brings a broken pipe (502) in its place.
			if pr.Out.ContentLength > 0 {
				h.Set("Expect", "100-continue")
			}
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]map[string]string{"error": {
				"code": "daemon_unreachable", "message": "the board's daemon: " + err.Error(), "hint": "see " + db + ".log",
			}})
		},
	}
}
