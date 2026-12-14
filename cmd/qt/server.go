// Server-side commands: `qt serve` runs the API server and `qt admin`
// administers workspaces and tokens directly on the data directory.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/blob"
	"github.com/cutie-hq/cutie/internal/control"
	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/hooks"
	"github.com/cutie-hq/cutie/internal/mcp"
	"github.com/cutie-hq/cutie/internal/metrics"
	"github.com/cutie-hq/cutie/internal/model"
	"github.com/cutie-hq/cutie/internal/store"
	"github.com/cutie-hq/cutie/internal/tenant"
	"github.com/cutie-hq/cutie/internal/ui"
)

// serverCmds returns `serve` and `admin`. They work on a local data
// directory, so they skip the client's CUTIE_URL/CUTIE_TOKEN config.
func serverCmds() []*cobra.Command {
	dataDir := new(string)
	var cmds []*cobra.Command
	for _, c := range []*cobra.Command{serveCmd(dataDir), adminCmd(dataDir)} {
		c.PersistentFlags().StringVar(dataDir, "data", envOr("CUTIE_DATA", "./data"), "data directory (env CUTIE_DATA)")
		c.PersistentPreRunE = func(*cobra.Command, []string) error { return nil }
		cmds = append(cmds, c)
	}
	return cmds
}

// healthcheckCmd probes the internal listener's /healthz. It exists for
// container HEALTHCHECKs: the distroless image has no shell or curl.
func healthcheckCmd() *cobra.Command {
	var addr string
	cmd := &cobra.Command{
		Use: "healthcheck", Short: "Exit 0 if the local server's /healthz answers (for container HEALTHCHECKs)", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return fmt.Errorf("--internal-addr %q: %w", addr, err)
			}
			if host == "" || host == "0.0.0.0" || host == "::" {
				host = "127.0.0.1"
			}
			c := &http.Client{Timeout: 2 * time.Second}
			resp, err := c.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
			if err != nil {
				return err
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("healthz: %s", resp.Status)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&addr, "internal-addr", envOr("CUTIE_INTERNAL_ADDR", "127.0.0.1:9090"), "the server's internal listen address (env CUTIE_INTERNAL_ADDR)")
	return cmd
}

// envDuration reads a duration from the environment, else def.
func envDuration(k string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(os.Getenv(k)); err == nil && d > 0 {
		return d
	}
	return def
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// splitList splits a comma-separated env value, dropping empty items.
func splitList(v string) []string {
	var out []string
	for _, e := range strings.Split(v, ",") {
		if e = strings.TrimSpace(e); e != "" {
			out = append(out, e)
		}
	}
	return out
}

// createControl opens the control database, creating the data directory
// if needed (serve and admin workspace add bootstrap a new install).
func createControl(dataDir string) (*control.Control, error) {
	if err := ensureDataDir(dataDir); err != nil {
		return nil, err
	}
	return control.Open(filepath.Join(dataDir, "system.db"))
}

// ensureDataDir creates dataDir if needed and checks that it is writable.
func ensureDataDir(dataDir string) error {
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return err
	}
	// SQLite reports an unwritable directory as "unable to open database
	// file", which reads like a missing path; say what is actually wrong.
	probe, err := os.CreateTemp(dataDir, ".write-probe-*")
	if err != nil {
		owner := ""
		if fi, serr := os.Stat(dataDir); serr == nil {
			if st, ok := fi.Sys().(*syscall.Stat_t); ok {
				owner = fmt.Sprintf(" (owned by %d:%d)", st.Uid, st.Gid)
			}
		}
		return fmt.Errorf("data directory %s%s is not writable by uid %d: %w\n"+
			"hint: chown the directory to uid %d, or run qt as its owner (Compose: CUTIE_UID/CUTIE_GID)",
			dataDir, owner, os.Getuid(), err, os.Getuid())
	}
	probe.Close()
	os.Remove(probe.Name())
	return nil
}

// openControl opens an existing control database. qt is also the everyday
// CLI, so an admin command run away from the server must fail rather than
// quietly create an empty install in the working directory.
func openControl(dataDir string) (*control.Control, error) {
	path := filepath.Join(dataDir, "system.db")
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("no cutie data directory at %s (no system.db): run admin commands on the server host, with --data or CUTIE_DATA pointing at its data directory", dataDir)
		}
		return nil, err
	}
	// Admin commands never migrate: a system.db at another schema belongs
	// to a server of another version.
	if err := control.CheckSchema(path); err != nil {
		return nil, err
	}
	return control.Open(path)
}

// bootstrapControl is openControl for admin workspace add, which may also
// start a new install: a missing system.db is created at this schema.
func bootstrapControl(dataDir string) (*control.Control, error) {
	if _, err := os.Stat(filepath.Join(dataDir, "system.db")); errors.Is(err, os.ErrNotExist) {
		return createControl(dataDir)
	}
	return openControl(dataDir)
}

func serveCmd(dataDir *string) *cobra.Command {
	var addr, internalAddr, level, syncMode, backupDir, localDB string
	var idle, backupEvery, idleExit, handoffHold time.Duration
	var backupKeep int
	var enablePprof, noUI, create, s3PathStyle, hooksAllowPrivate, insecureMinting, trustedProxy bool
	var blobBucket string
	var oidcIssuer, oidcClientID, oidcName string
	var ciIssuers []string
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the API server",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if localDB != "" {
				if cmd.Flags().Changed("addr") {
					return errors.New("--db serves a local board on its Unix socket only; --addr is for qt serve --data")
				}
				return serveLocal(cmd.Context(), localDB, create, idleExit)
			}
			var lv slog.Level
			if err := lv.UnmarshalText([]byte(level)); err != nil {
				return err
			}
			log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: lv}))
			slog.SetDefault(log)
			switch store.Sync(syncMode) {
			case store.SyncFull, store.SyncNormal:
			default:
				return fmt.Errorf("--sync must be full or normal, got %q", syncMode)
			}

			oidcCfg, err := oidcConfig(oidcIssuer, oidcClientID, os.Getenv("CUTIE_OIDC_CLIENT_SECRET"), oidcName)
			if err != nil {
				return err
			}
			if err := ensureDataDir(*dataDir); err != nil {
				return err
			}
			// Before listening: a bad S3 setting or bucket stops a deploy's
			// new server before it reports ready, while the old one serves.
			openBlobs, blobAttrs, err := checkBlobs(cmd.Context(), *dataDir, blobBucket, s3PathStyle)
			if err != nil {
				return err
			}
			var reg atomic.Pointer[tenant.Registry]
			m := metrics.New(func() int {
				if r := reg.Load(); r != nil {
					return r.Open()
				}
				return 0
			})

			// Listen before taking the data directory: during a hand-off
			// (see handoff.go) the old server is still running, and this
			// one holds requests at the gate until it takes over.
			g := newGate(handoffHold)
			// Request contexts derive from base, which is cancelled shortly
			// after shutdown starts: ordinary requests (milliseconds) finish
			// normally, while SSE / MCP streams end instead of holding
			// Shutdown open until its timeout.
			base, cancelBase := context.WithCancel(context.Background())
			defer cancelBase()
			public := &http.Server{Addr: addr, Handler: g, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
				BaseContext: func(net.Listener) context.Context { return base }}
			public.RegisterOnShutdown(func() { time.AfterFunc(time.Second, cancelBase) })
			imux := http.NewServeMux()
			imux.Handle("/metrics", m.Handler())
			if enablePprof {
				imux.HandleFunc("/debug/pprof/", pprof.Index)
				imux.HandleFunc("/debug/pprof/profile", pprof.Profile)
				imux.HandleFunc("/debug/pprof/trace", pprof.Trace)
				imux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
			}
			// /healthz: the process is up (liveness). /readyz: send traffic
			// here (readiness); see gate.
			imux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })
			imux.HandleFunc("/readyz", g.readyz)
			internal := &http.Server{Addr: internalAddr, Handler: imux, ReadHeaderTimeout: 10 * time.Second}

			errc := make(chan error, 2)
			go func() { errc <- public.ListenAndServe() }()
			if internalAddr != "" {
				go func() { errc <- internal.ListenAndServe() }()
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			shutdown := func() {
				g.draining.Store(true)
				log.Info("shutting down")
				sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				_ = public.Shutdown(sctx)
				_ = internal.Shutdown(sctx)
			}

			// Take the data directory. Closing the lock is the last thing
			// this process does (defers run in reverse), after every
			// workspace and the control DB are closed.
			lctx, cancelLock := context.WithCancel(ctx)
			defer cancelLock()
			lockc := make(chan error, 1)
			var lock *os.File
			go func() {
				var err error
				lock, err = waitServerLock(lctx, *dataDir, log)
				lockc <- err
			}()
			select {
			case err := <-lockc:
				if err != nil {
					shutdown()
					if ctx.Err() != nil {
						return nil // stopped while waiting
					}
					return err
				}
			case err := <-errc:
				cancelLock()
				<-lockc
				if lock != nil {
					lock.Close()
				}
				shutdown()
				return fmt.Errorf("listener failed: %w", err)
			}
			defer lock.Close()

			ctl, err := createControl(*dataDir)
			if err != nil {
				shutdown()
				return err
			}
			defer ctl.Close()
			// The membership sync reads the control DB when a workspace loads.
			svc := &api.Service{Ctl: ctl}
			// Outbound webhooks start delivering when their workspace loads.
			hk := hooks.New(hooks.Options{AllowPrivate: hooksAllowPrivate, Version: version, Logger: log})
			onLoad := func(ctx context.Context, h *tenant.Handle) error {
				err := svc.ReconcileMembers(ctx, h)
				hk.Opened(ctx, h)
				return err
			}
			r, err := tenant.NewRegistry(*dataDir, tenant.Options{Observer: m, Logger: log, IdleTTL: idle, Sync: store.Sync(syncMode), OnLoad: onLoad})
			if err != nil {
				shutdown()
				return err
			}
			hk.Bind(r)
			reg.Store(r)
			blobs, err := openBlobs()
			if err != nil {
				shutdown()
				r.Close()
				return err
			}
			log.Info("blob store", blobAttrs...)
			svc.Reg, svc.Blobs, svc.Hooks = r, blobs, hk
			// Workspaces whose hooks may have a backlog from before the
			// restart open now and deliver it.
			hk.Start(hooks.Pending(filepath.Join(*dataDir, "tenants")))
			mcp.Version = version
			for _, iss := range ciIssuers {
				if u, err := url.Parse(iss); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
					return fmt.Errorf("--ci-issuer %q is not an http(s) URL", iss)
				}
			}
			srv := &api.Server{Svc: svc, Log: log, Metrics: m, MCP: mcp.Handler(svc, log), Version: version, OIDC: oidcCfg, CIIssuers: ciIssuers,
				InsecureTokenMinting: insecureMinting, TrustedProxy: trustedProxy}
			if oidcCfg != nil {
				log.Info("oidc sign-in", "issuer", oidcCfg.Issuer, "client_id", oidcCfg.ClientID)
			}
			if insecureMinting {
				log.Warn("INSECURE: --insecure-token-minting is on: tokens, and browsers signed in with one, can mint and rotate tokens and approve device sign-ins and MCP clients. " +
					"A leaked token's tokens outlive its revocation until its owner's tokens are revoked")
			}
			if !noUI {
				srv.UI = ui.Handler()
			}
			if backupDir != "" {
				go backupLoop(base, log, r, filepath.Join(*dataDir, "system.db"), backupDir, backupEvery, backupKeep)
			}
			g.open(srv.Handler())
			log.Info("server listening", "sync", syncMode, "addr", addr, "internal", internalAddr, "data", *dataDir, "version", version)

			select {
			case <-ctx.Done():
			case err := <-errc:
				if !errors.Is(err, http.ErrServerClosed) {
					log.Error("listener failed", "err", err)
				}
			}
			shutdown()
			hk.Close() // flushes hook cursors while the workspaces are open
			r.Close()
			return nil
		},
	}
	cmd.Flags().StringVar(&addr, "addr", envOr("CUTIE_ADDR", ":8080"), "public listen address (env CUTIE_ADDR)")
	cmd.Flags().StringVar(&internalAddr, "internal-addr", envOr("CUTIE_INTERNAL_ADDR", "127.0.0.1:9090"), "metrics/pprof listen address; empty disables")
	cmd.Flags().BoolVar(&noUI, "no-ui", os.Getenv("CUTIE_NO_UI") == "1", "do not serve the web admin at / (env CUTIE_NO_UI=1)")
	cmd.Flags().BoolVar(&enablePprof, "pprof", os.Getenv("CUTIE_PPROF") == "1", "serve /debug/pprof on the internal listener (unauthenticated; env CUTIE_PPROF=1)")
	cmd.Flags().StringVar(&level, "log-level", envOr("CUTIE_LOG_LEVEL", "info"), "debug, info, warn, error")
	cmd.Flags().BoolVar(&hooksAllowPrivate, "hooks-allow-private", os.Getenv("CUTIE_HOOKS_ALLOW_PRIVATE") == "1",
		"let outbound webhooks reach loopback, private and link-local addresses, e.g. a self-hosted GitLab on the LAN (env CUTIE_HOOKS_ALLOW_PRIVATE=1)")
	cmd.Flags().BoolVar(&insecureMinting, "insecure-token-minting", os.Getenv("CUTIE_INSECURE_TOKEN_MINTING") == "1",
		"INSECURE: let a token, or a browser signed in with one, mint and rotate tokens and approve device sign-ins and MCP clients, "+
			"as without OIDC you otherwise can't; a leaked token's tokens then outlive its revocation until its owner's tokens are revoked (env CUTIE_INSECURE_TOKEN_MINTING=1)")
	cmd.Flags().BoolVar(&trustedProxy, "trusted-proxy", os.Getenv("CUTIE_TRUSTED_PROXY") == "1",
		"trust the last X-Forwarded-For hop as the client's address (shown when approving a device sign-in); "+
			"set it only behind a reverse proxy that sets that header (env CUTIE_TRUSTED_PROXY=1)")
	cmd.Flags().DurationVar(&idle, "idle-evict", 30*time.Minute, "unload workspaces idle this long")
	cmd.Flags().StringVar(&backupDir, "backup-dir", envOr("CUTIE_BACKUP_DIR", ""), "write periodic consistent snapshots of active workspaces here (ship with rclone/aws s3 sync)")
	cmd.Flags().DurationVar(&backupEvery, "backup-every", 15*time.Minute, "snapshot interval")
	cmd.Flags().IntVar(&backupKeep, "backup-keep", 8, "snapshots to keep per workspace")
	cmd.Flags().DurationVar(&handoffHold, "handoff-hold", envDuration("CUTIE_HANDOFF_HOLD", 15*time.Second),
		"while another server holds the data directory, hold requests this long for it to hand over (env CUTIE_HANDOFF_HOLD)")
	cmd.Flags().StringVar(&blobBucket, "blob-bucket", envOr("CUTIE_BLOB_BUCKET", ""), "S3 bucket for attachment bytes; the S3 blob store is used when AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY are set (env CUTIE_BLOB_BUCKET)")
	cmd.Flags().BoolVar(&s3PathStyle, "s3-path-style", os.Getenv("CUTIE_S3_PATH_STYLE") == "1", "address the blob bucket path-style (<endpoint>/<bucket>), as most S3-compatible servers need (env CUTIE_S3_PATH_STYLE=1)")
	cmd.Flags().StringVar(&oidcIssuer, "oidc-issuer", envOr("CUTIE_OIDC_ISSUER", ""), "OpenID Connect issuer URL for web sign-in; needs --oidc-client-id and env CUTIE_OIDC_CLIENT_SECRET (env CUTIE_OIDC_ISSUER)")
	cmd.Flags().StringVar(&oidcClientID, "oidc-client-id", envOr("CUTIE_OIDC_CLIENT_ID", ""), "OpenID Connect client id (env CUTIE_OIDC_CLIENT_ID)")
	cmd.Flags().StringSliceVar(&ciIssuers, "ci-issuer", splitList(os.Getenv("CUTIE_CI_ISSUERS")),
		"a self-hosted CI provider's OIDC issuer that CI trust policies may name, e.g. https://gitlab.example.com; repeatable (env CUTIE_CI_ISSUERS, comma-separated). https://gitlab.com and GitHub Actions are always allowed")
	cmd.Flags().StringVar(&oidcName, "oidc-name", envOr("CUTIE_OIDC_NAME", ""), "the provider's name on the sign-in button, e.g. GitLab (env CUTIE_OIDC_NAME)")
	cmd.Flags().StringVar(&syncMode, "sync", envOr("CUTIE_SYNC", "full"), "durability: full (fsync per commit; survives power loss) or normal (survives process crash only)")
	// The local daemon: qt starts it itself (see local.go).
	cmd.Flags().StringVar(&localDB, "db", "", "serve this local board (a .cutie/db) on the Unix socket next to it")
	cmd.Flags().BoolVar(&create, "create", false, "with --db: create the board (qt init)")
	cmd.Flags().DurationVar(&idleExit, "idle-exit", envDuration("CUTIE_DAEMON_IDLE", defaultIdleExit), "with --db: exit after this long with no requests (env CUTIE_DAEMON_IDLE)")
	for _, f := range []string{"db", "create", "idle-exit"} {
		cmd.Flags().MarkHidden(f)
	}
	return cmd
}

// oidcConfig checks the OIDC settings: all three or none. The secret comes
// only from the environment, never a flag (argv is visible to every user).
func oidcConfig(issuer, clientID, secret, name string) (*api.OIDCConfig, error) {
	if issuer == "" && clientID == "" && secret == "" {
		return nil, nil
	}
	if issuer == "" || clientID == "" || secret == "" {
		return nil, errors.New("OIDC sign-in needs --oidc-issuer (CUTIE_OIDC_ISSUER), --oidc-client-id (CUTIE_OIDC_CLIENT_ID) and CUTIE_OIDC_CLIENT_SECRET, or none of them")
	}
	if u, err := url.Parse(issuer); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("--oidc-issuer %q is not an http(s) URL", issuer)
	}
	return &api.OIDCConfig{Issuer: issuer, ClientID: clientID, ClientSecret: secret, Name: name}, nil
}

// checkBlobs picks the blob store: S3 when AWS_ACCESS_KEY_ID and
// AWS_SECRET_ACCESS_KEY are both set (endpoint, region and the rest come
// from the SDK's usual sources, AWS_ENDPOINT_URL included), otherwise the
// filesystem under <data>/blobs. It checks the settings and the S3 bucket
// but touches nothing in dataDir, so qt serve runs it before it listens.
// The returned open creates the store's directory (S3: its upload spool,
// clearing a crash's leftovers) and runs once qt serve holds the writer
// lock: a server waiting to take over must not delete the running one's
// uploads. attrs are what to log, never the secret.
func checkBlobs(ctx context.Context, dataDir, bucket string, pathStyle bool) (open func() (blob.Store, error), attrs []any, err error) {
	key, secret := os.Getenv("AWS_ACCESS_KEY_ID") != "", os.Getenv("AWS_SECRET_ACCESS_KEY") != ""
	switch {
	case key != secret:
		return nil, nil, errors.New("AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY must both be set for the S3 blob store, or neither for the filesystem one")
	case !key:
		if bucket != "" || pathStyle {
			return nil, nil, errors.New("--blob-bucket and --s3-path-style configure the S3 blob store, which needs AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY")
		}
		dir := filepath.Join(dataDir, "blobs")
		open = func() (blob.Store, error) { return blob.NewFS(dir) }
		return open, []any{"backend", "fs", "dir", dir}, nil
	case bucket == "":
		return nil, nil, errors.New("the S3 blob store (AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY are set) needs a bucket: --blob-bucket or CUTIE_BLOB_BUCKET")
	}
	s, err := blob.NewS3(ctx, blob.S3Config{Bucket: bucket, PathStyle: pathStyle, SpoolDir: filepath.Join(dataDir, "blobs-spool")})
	if err != nil {
		return nil, nil, err
	}
	endpoint := s.Endpoint()
	if endpoint == "" {
		endpoint = "aws"
	}
	open = func() (blob.Store, error) {
		if err := s.OpenSpool(); err != nil {
			return nil, err
		}
		return s, nil
	}
	return open, []any{"backend", "s3", "bucket", bucket, "endpoint", endpoint, "path_style", pathStyle}, nil
}

func printValue(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func adminCmd(dataDir *string) *cobra.Command {
	cmd := group(&cobra.Command{Use: "admin", SuggestFor: []string{"healthcheck"}, Short: "Administer workspaces, tokens and invites, verify and back up (operates on the data directory directly)"},
		adminWorkspaceCmd(dataDir), adminTokenCmd(dataDir), adminInviteCmd(dataDir), healthcheckCmd())

	var verifyDB string
	verifyCmd := &cobra.Command{
		Use:   "verify [workspace]",
		Short: "Replay the event log and check it reproduces the stored projections",
		Long: "Safe to run against a live server's data directory (read-only use of the tenant DB).\n" +
			"With no workspace it verifies a local board: --db, CUTIE_DB, or the .cutie/db found from here.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if len(args) == 0 {
				db := verifyDB
				if db == "" {
					db = os.Getenv("CUTIE_DB")
				}
				if db == "" {
					found, _, err := findLocalDB()
					if err != nil {
						return err
					}
					if found == "" {
						return errors.New("no workspace given and no local board found (pass a workspace, or --db)")
					}
					db = found
				}
				return verify(db)
			}
			ctl, err := openControl(*dataDir)
			if err != nil {
				return err
			}
			defer ctl.Close()
			w, err := ctl.Workspace(args[0])
			if err != nil {
				return err
			}
			return verify(filepath.Join(*dataDir, "tenants", w.ID+".db"))
		},
	}
	verifyCmd.Flags().StringVar(&verifyDB, "db", "", "a local board's db (.cutie/db)")
	cmd.AddCommand(verifyCmd)

	cmd.AddCommand(&cobra.Command{
		Use: "backup <workspace> <dest-file>", Short: "Write a consistent snapshot of a workspace (VACUUM INTO)", Args: cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			ctl, err := openControl(*dataDir)
			if err != nil {
				return err
			}
			defer ctl.Close()
			w, err := ctl.Workspace(args[0])
			if err != nil {
				return err
			}
			db, err := store.OpenReadOnlyDB(filepath.Join(*dataDir, "tenants", w.ID+".db"))
			if err != nil {
				return err
			}
			defer db.Close()
			return db.Backup(args[1])
		},
	})
	return cmd
}

func adminWorkspaceCmd(dataDir *string) *cobra.Command {
	return group(&cobra.Command{Use: "workspace", Short: "List and create workspaces", SuggestFor: []string{"create-workspace"}},
		&cobra.Command{
			Use: "ls", Short: "List workspaces", Args: cobra.NoArgs,
			RunE: func(_ *cobra.Command, _ []string) error {
				ctl, err := openControl(*dataDir)
				if err != nil {
					return err
				}
				defer ctl.Close()
				ws, err := ctl.Workspaces()
				if err != nil {
					return err
				}
				if ws == nil {
					ws = []control.Workspace{}
				}
				return printValue(ws)
			},
		},
		&cobra.Command{
			Use: "add <name>", Short: "Create a workspace", Args: cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				ctl, err := bootstrapControl(*dataDir)
				if err != nil {
					return err
				}
				defer ctl.Close()
				w, err := ctl.CreateWorkspace(args[0])
				if err != nil {
					return err
				}
				return printValue(w)
			},
		})
}

func adminTokenCmd(dataDir *string) *cobra.Command {
	var scope, name string
	add := &cobra.Command{
		Use: "add <workspace> <principal>", Short: "Mint an API token (printed once)",
		Long: "Mints a token that acts as <principal> and prints it once. A token made here has no owner, so only admins " +
			"see it (Agent tokens → All, or qt admin token ls). With --name, leases the token takes " +
			"carry the name as their agent, and the web UI shows that name with the holder (the " +
			"principal) under it on the Agent View and after it on lease bars. Without --name, it " +
			"shows the holder alone.",
		Args: cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			ctl, err := openControl(*dataDir)
			if err != nil {
				return err
			}
			defer ctl.Close()
			w, err := ctl.Workspace(args[0])
			if err != nil {
				return err
			}
			sc, err := model.ParseScope(scope)
			if err != nil {
				return err
			}
			raw, info, err := ctl.MintToken(control.ServerAdmin, w.ID, args[1], sc, "", name)
			if err != nil {
				return err
			}
			return printValue(map[string]any{"token": raw, "info": info, "workspace": w.ID})
		},
	}
	add.Flags().StringVar(&scope, "scope", "write", "read, write or admin")
	add.Flags().StringVar(&name, "name", "", "the token's name: the agent identity its leases carry")
	return group(&cobra.Command{Use: "token", Short: "List, mint, rotate and revoke API tokens", SuggestFor: []string{"create-token", "revoke-token"}},
		&cobra.Command{
			Use: "ls <workspace>", Short: "List tokens", Args: cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				ctl, err := openControl(*dataDir)
				if err != nil {
					return err
				}
				defer ctl.Close()
				w, err := ctl.Workspace(args[0])
				if err != nil {
					return err
				}
				ts, err := ctl.Tokens(w.ID)
				if err != nil {
					return err
				}
				return printValue(ts)
			},
		},
		add,
		&cobra.Command{
			Use: "rm <workspace> <token-id>", Short: "Revoke a token", Args: cobra.ExactArgs(2),
			RunE: func(_ *cobra.Command, args []string) error {
				ctl, err := openControl(*dataDir)
				if err != nil {
					return err
				}
				defer ctl.Close()
				w, err := ctl.Workspace(args[0])
				if err != nil {
					return err
				}
				before, err := ctl.CredentialedPrincipals(w.ID)
				if err != nil {
					return err
				}
				if err := ctl.RevokeToken(control.ServerAdmin, w.ID, args[1]); err != nil {
					return err
				}
				// Against the server, a service principal left with no
				// credential leaves the workspace (design.md §12). This offline
				// tool can't write member.removed, so say how.
				gone, err := ctl.Uncredentialed(w.ID, before)
				if err != nil {
					return err
				}
				for _, p := range gone {
					fmt.Fprintf(os.Stderr, "%s has no credential left, but this offline tool can't remove it from the workspace: it stays assignable and on its open tickets until `qt member rm %s` (as an admin, against the server)\n", p, p)
				}
				return nil
			},
		},
		&cobra.Command{
			Use:   "rotate <workspace> <token-id>",
			Short: "Replace a token's secret (the new token is printed once)",
			Long: "Mints a token with the same principal, owner, scope and name and revokes the old one, " +
				"in one transaction. Membership, assignments and leases are untouched, so it works with " +
				"the server running or not. Use it, not rm then add, to replace a credential.",
			Args: cobra.ExactArgs(2),
			RunE: func(_ *cobra.Command, args []string) error {
				ctl, err := openControl(*dataDir)
				if err != nil {
					return err
				}
				defer ctl.Close()
				w, err := ctl.Workspace(args[0])
				if err != nil {
					return err
				}
				raw, info, err := ctl.RotateToken(control.ServerAdmin, w.ID, args[1])
				// A device, MCP-client or CI token is refused with a hint that
				// says what replaces it instead; print it, as invite does.
				var me *model.Error
				if errors.As(err, &me) && me.Hint != "" {
					return fmt.Errorf("%w\nhint: %s", err, me.Hint)
				}
				if err != nil {
					return err
				}
				return printValue(map[string]any{"token": raw, "info": info, "workspace": w.ID})
			},
		})
}

// adminInviteCmd invites people to sign in through OIDC from the server,
// so the first admin needs no token (T-120). It runs the control-DB half of
// /v1/identities with the same functions; it can't reach a running server's
// event log, so membership follows `admin token add` (design.md §12): an
// invitee joins the log on their first write or the next workspace load.
func adminInviteCmd(dataDir *string) *cobra.Command {
	var principal, scope string
	add := &cobra.Command{
		Use: "add <workspace> <email>", Short: "Invite someone to sign in through the identity provider", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctl, err := openControl(*dataDir)
			if err != nil {
				return err
			}
			defer ctl.Close()
			w, err := ctl.Workspace(args[0])
			if err != nil {
				return err
			}
			sc, err := model.ParseScope(scope)
			if err != nil {
				return err
			}
			email := args[1]
			p := principal
			if p == "" {
				local, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(email)), "@")
				p = local
			}
			if err := control.ValidPrincipal(p); err != nil {
				var me *model.Error
				if principal == "" && errors.As(err, &me) {
					me.Hint = "pass the principal they act as: --principal <name>"
				}
				return err
			}
			if err := ctl.CheckInvite(email); err != nil {
				return err
			}
			if err := refuseFormer(cmd.Context(), filepath.Join(*dataDir, "tenants", w.ID+".db"), p); err != nil {
				return err
			}
			id, err := ctl.CreateIdentity(control.ServerAdmin, w.ID, email, p, sc)
			if err != nil {
				return err
			}
			return printValue(id)
		},
	}
	add.Flags().StringVar(&principal, "principal", "", "who they act as (default: the email's local part)")
	add.Flags().StringVar(&scope, "scope", "write", "read, write or admin")
	inv := group(&cobra.Command{Use: "invite", Short: "List, add and remove sign-in invites", SuggestFor: []string{"identity", "identities", "people"}},
		&cobra.Command{
			Use: "ls <workspace>", Short: "List invites, pending or bound", Args: cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				ctl, err := openControl(*dataDir)
				if err != nil {
					return err
				}
				defer ctl.Close()
				w, err := ctl.Workspace(args[0])
				if err != nil {
					return err
				}
				ids, err := ctl.Identities(w.ID)
				if err != nil {
					return err
				}
				if ids == nil {
					ids = []control.Identity{}
				}
				return printValue(ids)
			},
		},
		add,
		&cobra.Command{
			Use: "rm <workspace> <email|id>", Short: "Remove an invite: signs them out and revokes their tokens", Args: cobra.ExactArgs(2),
			RunE: func(_ *cobra.Command, args []string) error {
				ctl, err := openControl(*dataDir)
				if err != nil {
					return err
				}
				defer ctl.Close()
				w, err := ctl.Workspace(args[0])
				if err != nil {
					return err
				}
				ids, err := ctl.Identities(w.ID)
				if err != nil {
					return err
				}
				key := strings.ToLower(strings.TrimSpace(args[1]))
				var found *control.Identity
				for i := range ids {
					if ids[i].ID == args[1] || ids[i].Email == key {
						found = &ids[i]
						break
					}
				}
				if found == nil {
					return model.NotFound("no invite %q in workspace %s", args[1], w.Name).WithHint("`qt admin invite ls " + args[0] + "` lists them")
				}
				// The same transaction Settings → People runs: the invite, their
				// sessions and every token acting as or owned by them.
				if _, err := ctl.RemoveMember(control.ServerAdmin, w.ID, found.Principal); err != nil {
					return err
				}
				return printValue(map[string]any{
					"removed": found,
					"hint":    "signed out and tokens revoked (a running server notices within 30 s); if " + found.Principal + " joined the board, `qt member rm " + found.Principal + "` as an admin ends that membership and unassigns their open tickets",
				})
			},
		})
	// The control DB's errors carry hints the API would send; print them.
	for _, c := range inv.Commands() {
		run := c.RunE
		if run == nil {
			continue
		}
		c.RunE = func(cmd *cobra.Command, args []string) error {
			err := run(cmd, args)
			var me *model.Error
			if errors.As(err, &me) && me.Hint != "" {
				return fmt.Errorf("%w\nhint: %s", err, me.Hint)
			}
			return err
		}
	}
	return inv
}

// refuseFormer refuses inviting under a former member's principal, as
// POST /v1/identities does: a new person must not inherit an old one's
// history. A workspace never opened has no tenant DB and no members.
func refuseFormer(ctx context.Context, tenantDB, p string) error {
	db, err := store.OpenReadOnlyDB(tenantDB)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("workspace database: %w", err)
	}
	defer db.Close()
	former, err := db.FormerMember(ctx, p)
	if err != nil {
		return err
	}
	if former {
		return model.Invalid("%s is a former member of this workspace", p).
			WithHint("to bring the same person back, an admin runs `qt member add " + p + "` first; otherwise pick another principal (--principal)")
	}
	return nil
}

func verify(path string) error {
	db, err := store.OpenReadOnlyDB(path)
	if err != nil {
		return fmt.Errorf("workspace database: %w", err)
	}
	defer db.Close()
	snap, _, err := db.Load()
	if err != nil {
		return err
	}
	loaded, _ := json.Marshal(engine.NewState(snap).Snapshot())
	rp := engine.NewReplayer()
	if err := db.AllEvents(context.Background(), rp.Apply); err != nil {
		return err
	}
	replayed, _ := json.Marshal(rp.State().Snapshot())
	comments, err := db.AllComments(context.Background())
	if err != nil {
		return err
	}
	cj, _ := json.Marshal(comments)
	rj, _ := json.Marshal(rp.Comments)
	if string(loaded) != string(replayed) {
		return fmt.Errorf("MISMATCH: projections differ from event replay (seq %d)", snap.LastSeq)
	}
	if len(comments) != len(rp.Comments) || (len(comments) > 0 && string(cj) != string(rj)) {
		return fmt.Errorf("MISMATCH: comments differ from event replay")
	}
	for i, c := range comments { // the wire form leaves the agent out (T-203)
		if c.Agent != rp.Comments[i].Agent {
			return fmt.Errorf("MISMATCH: comment %d's agent differs from event replay", c.ID)
		}
	}
	if err := verifyHookSecrets(snap); err != nil {
		return err
	}
	if rp.AssigneeViolations > 0 {
		return fmt.Errorf("INTEGRITY: %d events assign a non-member after the workspace's first member.* event:\n  %s",
			rp.AssigneeViolations, strings.Join(rp.FirstViolations, "\n  "))
	}
	atts := 0
	for _, as := range snap.Attachments {
		atts += len(as)
	}
	members := 0
	for _, m := range snap.Members {
		if m.Current {
			members++
		}
	}
	fmt.Printf("ok: %d tickets, %d comments, %d attachments, %d members, seq %d — projections match event replay\n", len(snap.Tickets), len(comments), atts, members, snap.LastSeq)
	return nil
}

// verifyHookSecrets checks every hook has its URL and secret in the side
// table, and that the URL matches the fingerprint its events recorded. The
// side tables are not projections of events, so this is all verify checks
// of them (T-101).
func verifyHookSecrets(snap *engine.Snapshot) error {
	for _, h := range snap.Hooks {
		sec, ok := snap.HookSecrets[h.ID]
		if !ok || sec.Secret == "" {
			return fmt.Errorf("INTEGRITY: hook %s has no URL or secret (hook_secrets row missing)", h.ID)
		}
		if _, sum := engine.HookDest(sec.URL); sum != h.URLSHA256 {
			return fmt.Errorf("INTEGRITY: hook %s's URL does not match the url_sha256 its events recorded", h.ID)
		}
	}
	return nil
}

// backupLoop snapshots every workspace that changed since its last
// snapshot (VACUUM INTO: consistent, compacted, doesn't block the writer).
// Workspaces that are not loaded haven't changed since they were unloaded,
// and were snapshotted while open.
func backupLoop(ctx context.Context, log *slog.Logger, reg *tenant.Registry, systemDB, dir string, every time.Duration, keep int) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		log.Error("backup dir", "err", err)
		return
	}
	lastSeq := map[string]uint64{}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		stamp := time.Now().UTC().Format("20060102T150405Z")
		reg.ForEach(func(h *tenant.Handle) {
			seq := h.Tenant.CommittedSeq()
			if seq == lastSeq[h.ID] {
				return
			}
			dest := filepath.Join(dir, h.ID+"-"+stamp+".db")
			if err := h.DB.Backup(dest); err != nil {
				log.Error("backup failed", "workspace", h.ID, "err", err)
				return
			}
			lastSeq[h.ID] = seq
			prune(dir, h.ID+"-", keep)
		})
		// The control DB is small; snapshot it every round.
		if err := vacuumInto(systemDB, filepath.Join(dir, "system-"+stamp+".db")); err != nil {
			log.Error("system backup failed", "err", err)
		} else {
			prune(dir, "system-", keep)
		}
	}
}

func prune(dir, prefix string, keep int) {
	matches, _ := filepath.Glob(filepath.Join(dir, prefix+"*.db"))
	if len(matches) <= keep {
		return
	}
	// Timestamps sort lexically.
	for _, m := range matches[:len(matches)-keep] {
		os.Remove(m)
	}
}

func vacuumInto(src, dest string) error {
	db, err := store.OpenReadOnly(src)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec(`VACUUM INTO ?`, dest)
	return err
}
