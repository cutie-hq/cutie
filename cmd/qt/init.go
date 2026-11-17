package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

func initCmd() *cobra.Command {
	var dir, name, prefix string
	var yes bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Create a local board (qt.db) next to the repo: no server, no login",
		Long: `Creates qt.db with the default statuses and one project, and adds qt.db* to the
.gitignore next to it. The default place is next to the main checkout's .git
(a linked worktree uses its main checkout's board), else the current
directory. qt then finds the board from anywhere in the repo and runs a small
daemon next to it that every qt process and qt mcp session shares.`,
		Args:              cobra.NoArgs,
		PersistentPreRunE: func(*cobra.Command, []string) error { return nil },
		RunE: func(cmd *cobra.Command, _ []string) error {
			if dir == "" {
				var err error
				if dir, err = defaultBoardDir(); err != nil {
					return err
				}
			}
			db, err := canonDB(filepath.Join(dir, dbName))
			if err != nil {
				return err
			}
			if isFile(db) {
				fmt.Fprintf(cmd.OutOrStdout(), "%s already exists\n", db)
				return nil
			}
			if !yes {
				if !isTTY(cmd.InOrStdin()) {
					return fmt.Errorf("pass --yes to create %s without a terminal to confirm on", db)
				}
				if !newPrompter(cmd).yes("Create a quick-ticket board at " + db + "?") {
					return errors.New("not created")
				}
			}
			return createBoard(cmd.OutOrStdout(), db, name, prefix)
		},
	}
	f := cmd.Flags()
	f.StringVar(&dir, "path", "", "directory for qt.db (default: next to the main checkout's .git, else here)")
	f.StringVar(&name, "name", "Main", "the project's name")
	f.StringVar(&prefix, "prefix", "T", "the project's ticket id prefix (T-1, T-2, ...)")
	f.BoolVarP(&yes, "yes", "y", false, "don't ask to confirm")
	return cmd
}

// offerInit asks, in a terminal, to create a board when nothing resolved,
// then resolves again.
func offerInit(cmd *cobra.Command) (*target, error) {
	dir, err := defaultBoardDir()
	if err != nil {
		return nil, err
	}
	db, err := canonDB(filepath.Join(dir, dbName))
	if err != nil {
		return nil, err
	}
	fmt.Fprintln(cmd.ErrOrStderr(), "No quick-ticket board here (qt auth login uses a server instead).")
	if !newPrompter(cmd).yes("Create a local board at " + db + "?") {
		return nil, errNoBoard
	}
	if err := createBoard(cmd.ErrOrStderr(), db, "Main", "T"); err != nil {
		return nil, err
	}
	return resolveTarget()
}

// initActor is who creates the board's first project.
func initActor() string {
	if asFlag != "" {
		return asFlag
	}
	if v := os.Getenv("QT_AS"); v != "" {
		return v
	}
	return fallbackActor()
}

// createBoard starts a daemon that creates db, adds the project and
// ignores the board in git. If the project can't be created, the new
// board is removed again.
func createBoard(out io.Writer, db, name, prefix string) error {
	if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
		return err
	}
	if err := ensureDaemon(db, true, true); err != nil {
		return err
	}
	c := localClient(db, initActor())
	if err := c.Do(context.Background(), "POST", "/v1/projects", map[string]string{"prefix": prefix, "name": name}, nil); err != nil {
		stopDaemon(db)
		for _, suffix := range []string{"", "-wal", "-shm"} {
			os.Remove(db + suffix)
		}
		return fmt.Errorf("creating project %s: %w", prefix, err)
	}
	fmt.Fprintf(out, "Created %s (project %s, tickets %s-1, %s-2, ...)\n", db, name, strings.ToUpper(prefix), strings.ToUpper(prefix))
	ignored, err := ignoreBoard(filepath.Dir(db))
	if err != nil {
		return fmt.Errorf("the board is ready, but .gitignore: %w", err)
	}
	if ignored != "" {
		fmt.Fprintf(out, "Added qt.db* to %s\n", ignored)
	}
	return nil
}

// stopDaemon asks db's daemon to exit and waits until it has (its lock is
// free).
func stopDaemon(db string) {
	if res, err := probe(sockPath(db)).Post("http://qt/local/shutdown", "", nil); err == nil {
		res.Body.Close()
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		if lockFree(db) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// boardFiles are the files a board keeps next to its .git: the db, its
// WAL (which holds recent tickets), the daemon's files and the blobs.
var boardFiles = []string{dbName, dbName + "-wal", dbName + "-shm", dbName + ".sock", dbName + ".lock", dbName + ".log", dbName + ".blobs"}

// ignoreBoard appends qt.db* (the db, its -wal and -shm, the daemon's
// .sock, .lock and .log, and the .blobs directory) to the .gitignore in dir, unless git already
// ignores every one of them there or the line is present. It returns the
// file it changed, or "".
func ignoreBoard(dir string) (string, error) {
	if _, ok := repoAt(dir); ok {
		ignored := true
		for _, f := range boardFiles {
			if exec.Command("git", "-C", dir, "check-ignore", "-q", f).Run() != nil {
				ignored = false
				break
			}
		}
		if ignored {
			return "", nil
		}
	}
	path := filepath.Join(dir, ".gitignore")
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	for _, line := range strings.Split(string(b), "\n") {
		if l := strings.TrimSpace(line); l == "qt.db*" || l == "/qt.db*" {
			return "", nil
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return "", err
	}
	line := "qt.db*\n"
	if len(b) > 0 && !strings.HasSuffix(string(b), "\n") {
		line = "\n" + line
	}
	if _, err := f.WriteString(line); err != nil {
		f.Close()
		return "", err
	}
	return path, f.Close()
}
