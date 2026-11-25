package control

import (
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"strings"

	"github.com/brendanstennett/quick-ticket/internal/sqlmigrate"
)

//go:embed migrations/*.sql
var migrations embed.FS

// migrationFS is the embedded migrations, rooted at their directory.
func migrationFS() fs.FS {
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err)
	}
	return sub
}

// migrate brings system.db to this binary's schema, refusing one a newer
// qt wrote.
func migrate(db *sql.DB, path string) error {
	if err := baseline(db); err != nil {
		return fmt.Errorf("control schema: %w", err)
	}
	if _, err := sqlmigrate.Up(db, migrationFS(), path); err != nil {
		return fmt.Errorf("control schema: %w", err)
	}
	return nil
}

// baseline stamps a system.db made before numbered migrations (user_version
// 0, tables already there) as version 1: it runs 0001_init.sql over it,
// which only creates what is missing, and adds the tokens columns an older
// install lacks, in one transaction. Nothing new goes through addColumns:
// later changes are migrations.
func baseline(db *sql.DB) error {
	// The common case, an already-versioned DB, skips the write lock.
	if ver, err := sqlmigrate.Version(db); err != nil || ver != 0 {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var ver, legacy int
	if err := tx.QueryRow(`PRAGMA user_version`).Scan(&ver); err != nil {
		return err
	}
	if err := tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'tokens'`).Scan(&legacy); err != nil {
		return err
	}
	if ver != 0 || legacy == 0 {
		return nil
	}
	body, err := fs.ReadFile(migrationFS(), "0001_init.sql")
	if err != nil {
		return err
	}
	if _, err := tx.Exec(string(body)); err != nil {
		return fmt.Errorf("baseline: %w", err)
	}
	if err := addColumns(tx, "tokens", "owner TEXT", "name TEXT", "parent TEXT", "kind TEXT", "last_used_at INTEGER"); err != nil {
		return fmt.Errorf("baseline: %w", err)
	}
	if _, err := tx.Exec(`PRAGMA user_version = 1`); err != nil {
		return err
	}
	return tx.Commit()
}

// addColumns adds each column ("name TYPE") the table lacks. Only baseline
// uses it, for the columns tokens gained before migrations existed.
func addColumns(tx *sql.Tx, table string, cols ...string) error {
	rows, err := tx.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		have[n] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range cols {
		if name, _, _ := strings.Cut(c, " "); !have[name] {
			if _, err := tx.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + c); err != nil {
				return err
			}
		}
	}
	return nil
}

// CheckSchema refuses a system.db at a different schema version than this
// binary's, without changing it: admin tools check before opening, so they
// never migrate a database a running server owns.
func CheckSchema(path string) error {
	if _, err := os.Stat(path); err != nil {
		return err
	}
	db, err := sql.Open("sqlite3", "file:"+url.PathEscape(path)+"?mode=ro&_busy_timeout=5000")
	if err != nil {
		return err
	}
	defer db.Close()
	return sqlmigrate.Check(db, migrationFS(), path)
}
