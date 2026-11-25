// Package sqlmigrate applies numbered SQL migrations (NNNN_name.sql) to a
// SQLite database, tracking the schema version in PRAGMA user_version. The
// workspace store and the control DB each keep their own migration set and
// share this runner.
package sqlmigrate

import (
	"database/sql"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
)

// Latest is the highest migration number in fsys (rooted at the
// migrations directory).
func Latest(fsys fs.FS) (int, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return 0, err
	}
	latest := 0
	for _, e := range entries {
		if n, err := strconv.Atoi(strings.SplitN(e.Name(), "_", 2)[0]); err == nil {
			latest = max(latest, n)
		}
	}
	return latest, nil
}

// Version reads the database's schema version.
func Version(db *sql.DB) (int, error) {
	var ver int
	err := db.QueryRow(`PRAGMA user_version`).Scan(&ver)
	return ver, err
}

// Up applies every migration in fsys numbered above the database's
// version, each in its own transaction, and returns the version it started
// from (0 for a new database). path names the database in errors.
func Up(db *sql.DB, fsys fs.FS, path string) (from int, err error) {
	ver, err := Version(db)
	if err != nil {
		return 0, err
	}
	// A newer binary wrote this database: running on a schema we don't know
	// could corrupt it, so refuse rather than skip the migrations.
	if latest, err := Latest(fsys); err != nil {
		return ver, err
	} else if ver > latest {
		return ver, fmt.Errorf("%s is at schema %d, newer than this qt (schema %d): upgrade qt", path, ver, latest)
	}
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return ver, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		num, err := strconv.Atoi(strings.SplitN(e.Name(), "_", 2)[0])
		if err != nil || num <= ver {
			continue
		}
		body, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return ver, err
		}
		tx, err := db.Begin()
		if err != nil {
			return ver, err
		}
		if _, err := tx.Exec(string(body)); err != nil {
			tx.Rollback()
			return ver, fmt.Errorf("migration %s: %w", e.Name(), err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, num)); err != nil {
			tx.Rollback()
			return ver, err
		}
		if err := tx.Commit(); err != nil {
			return ver, err
		}
	}
	return ver, nil
}

// Check refuses a database whose schema version differs from the latest
// migration in fsys, without changing it: admin tools use it so they never
// migrate a database a running server owns.
func Check(db *sql.DB, fsys fs.FS, path string) error {
	ver, err := Version(db)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	if want, err := Latest(fsys); err != nil || ver != want {
		return fmt.Errorf("%s is at schema %d, this binary expects %d; open it with the server first", path, ver, want)
	}
	return nil
}
