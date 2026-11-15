// Command qteval is the search eval (T-70): can an agent find a ticket it
// only half-remembers? It loads a fixed corpus into a fresh workspace (in
// process: the real HTTP handler on a loopback listener, SQLite in a temp
// directory), replays blind queries the way agents and the web search box
// send them, and prints where each target landed, against a checked-in
// baseline. On demand only; not part of `make test` or CI.
//
//	make eval-search                      # report, with deltas against the baseline
//	make eval-search EVALFLAGS=-update    # also rewrite eval/search/baseline.json
//
// The data (eval/search) and how it was made are described in
// eval/search/README.md.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/api"
	"github.com/brendanstennett/quick-ticket/internal/client"
	"github.com/brendanstennett/quick-ticket/internal/control"
	"github.com/brendanstennett/quick-ticket/internal/model"
	"github.com/brendanstennett/quick-ticket/internal/store"
	"github.com/brendanstennett/quick-ticket/internal/tenant"
)

func main() {
	data := flag.String("data", "eval/search", "eval data directory")
	baseline := flag.String("baseline", "", "baseline to compare with (default <data>/baseline.json)")
	update := flag.Bool("update", false, "write the results as the new baseline")
	out := flag.String("out", "", "also write every query's result as JSON lines to this file")
	dir := flag.String("dir", "", "directory for the temporary workspace (default: the system temp dir)")
	keep := flag.Bool("keep", false, "keep the temporary workspace")
	flag.Parse()
	if *baseline == "" {
		*baseline = filepath.Join(*data, "baseline.json")
	}
	if err := run(*data, *baseline, *update, *out, *dir, *keep); err != nil {
		fmt.Fprintln(os.Stderr, "qteval:", err)
		os.Exit(1)
	}
}

func run(data, baselinePath string, update bool, out, tmpRoot string, keep bool) error {
	corpus, err := readCorpus(data)
	if err != nil {
		return err
	}
	suites, err := readCases(data)
	if err != nil {
		return err
	}

	dir, err := os.MkdirTemp(tmpRoot, "qteval-")
	if err != nil {
		return err
	}
	if keep {
		fmt.Fprintln(os.Stderr, "workspace kept in", dir)
	} else {
		defer os.RemoveAll(dir)
	}
	env, err := start(dir)
	if err != nil {
		return err
	}
	defer env.close()

	t0 := time.Now()
	keys, stats, err := load(env.c, corpus)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "loaded %d tickets and %d comments in %s\n", stats.Tickets, stats.Comments, time.Since(t0).Round(time.Millisecond))

	wi, err := openWhatIf(env.dbPath)
	if err != nil {
		return err
	}
	defer wi.close()

	var all []result
	for _, s := range suites {
		t0 := time.Now()
		rs, err := replay(env.c, wi, keys, s)
		if err != nil {
			return fmt.Errorf("%s: %w", s.writer, err)
		}
		all = append(all, rs...)
		fmt.Fprintf(os.Stderr, "replayed %d %s cases in %s\n", len(s.cases), s.writer, time.Since(t0).Round(time.Millisecond))
	}
	if out != "" {
		if err := writeResults(out, all); err != nil {
			return err
		}
	}

	now := summarize(stats, suites, all)
	var base *summary
	if b, err := os.ReadFile(baselinePath); err == nil {
		base = new(summary)
		if err := json.Unmarshal(b, base); err != nil {
			return fmt.Errorf("%s: %w", baselinePath, err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	report(os.Stdout, now, base, suites)
	if update {
		b, err := json.MarshalIndent(now, "", " ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(baselinePath, append(b, '\n'), 0o644); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "wrote", baselinePath)
	}
	return nil
}

// env is an in-process server over a fresh workspace.
type env struct {
	ctl    *control.Control
	reg    *tenant.Registry
	hs     *httptest.Server
	c      *client.Client
	dbPath string
}

func start(dir string) (*env, error) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctl, err := control.Open(filepath.Join(dir, "system.db"))
	if err != nil {
		return nil, err
	}
	ws, err := ctl.CreateWorkspace("eval")
	if err != nil {
		ctl.Close()
		return nil, err
	}
	tok, _, err := ctl.CreateToken(ws.ID, "eval", model.ScopeAdmin)
	if err != nil {
		ctl.Close()
		return nil, err
	}
	// Durability doesn't matter here; NORMAL keeps the load quick.
	reg, err := tenant.NewRegistry(dir, tenant.Options{Logger: quiet, Sync: store.SyncNormal})
	if err != nil {
		ctl.Close()
		return nil, err
	}
	srv := &api.Server{Svc: &api.Service{Ctl: ctl, Reg: reg}, Log: quiet}
	hs := httptest.NewServer(srv.Handler())
	return &env{ctl: ctl, reg: reg, hs: hs, c: client.New(hs.URL, tok), dbPath: reg.Path(ws.ID)}, nil
}

func (e *env) close() {
	e.hs.Close()
	e.reg.Close()
	e.ctl.Close()
}

func writeResults(path string, rs []result) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	for _, r := range rs {
		if err := enc.Encode(r); err != nil {
			f.Close()
			return err
		}
	}
	return f.Close()
}
