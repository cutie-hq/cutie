//go:build !sqlite_fts5

package store

// The schema uses FTS5, which mattn/go-sqlite3 only compiles in with the
// sqlite_fts5 build tag. Fail loudly instead of at the first migration.
func init() {
	panic("quick-ticket must be built with -tags sqlite_fts5 (use make, or set GOFLAGS=-tags=sqlite_fts5)")
}
