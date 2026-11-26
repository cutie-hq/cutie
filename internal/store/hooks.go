package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/engine"
)

// commitHooks writes a batch's hook projection rows and side-table rows
// (T-101). Hooks are few and rarely written, so plain Exec is enough; the
// common case, a deliverer's cursor, is one upsert into hook_status.
func commitHooks(tx *sql.Tx, b *engine.Batch) error {
	for _, id := range b.DeletedHooks {
		if _, err := tx.Exec(`DELETE FROM hooks WHERE id = ?`, id); err != nil {
			return fmt.Errorf("hook %s: %w", id, err)
		}
	}
	for _, h := range b.Hooks {
		f, _ := json.Marshal(h.Filter)
		if _, err := tx.Exec(`INSERT INTO hooks(id, dest, url_sha256, filter, enabled, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET dest=excluded.dest, url_sha256=excluded.url_sha256, filter=excluded.filter, enabled=excluded.enabled`,
			h.ID, h.Dest, h.URLSHA256, string(f), h.Enabled, h.CreatedBy, h.CreatedAt.UnixNano()); err != nil {
			return fmt.Errorf("hook %s: %w", h.ID, err)
		}
	}
	for id, v := range b.HookSecrets {
		var err error
		if v == nil {
			_, err = tx.Exec(`DELETE FROM hook_secrets WHERE id = ?`, id)
		} else {
			_, err = tx.Exec(`INSERT INTO hook_secrets(id, url, secret) VALUES (?, ?, ?)
				ON CONFLICT(id) DO UPDATE SET url=excluded.url, secret=excluded.secret`, id, v.URL, v.Secret)
		}
		if err != nil {
			return fmt.Errorf("hook secret %s: %w", id, err)
		}
	}
	for id, v := range b.HookStatus {
		var err error
		if v == nil {
			_, err = tx.Exec(`DELETE FROM hook_status WHERE id = ?`, id)
		} else {
			_, err = tx.Exec(`INSERT INTO hook_status(id, cursor, cursor_ts, failing_since, last_error) VALUES (?, ?, ?, ?, ?)
				ON CONFLICT(id) DO UPDATE SET cursor=excluded.cursor, cursor_ts=excluded.cursor_ts,
				failing_since=excluded.failing_since, last_error=excluded.last_error`,
				id, v.Cursor, unixNano(v.CursorTS), unixNano(v.FailingSince), v.LastError)
		}
		if err != nil {
			return fmt.Errorf("hook status %s: %w", id, err)
		}
	}
	return nil
}

func unixNano(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

func fromNano(ns int64) time.Time {
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns).UTC()
}

// loadHooks reads the hook tables into snap.
func loadHooks(db *sql.DB, snap *engine.Snapshot) error {
	rows, err := db.Query(`SELECT id, dest, url_sha256, filter, enabled, created_by, created_at FROM hooks ORDER BY id`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var h engine.Hook
		var f string
		var ca int64
		if err := rows.Scan(&h.ID, &h.Dest, &h.URLSHA256, &f, &h.Enabled, &h.CreatedBy, &ca); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal([]byte(f), &h.Filter); err != nil {
			rows.Close()
			return fmt.Errorf("hook %s filter: %w", h.ID, err)
		}
		h.CreatedAt = time.Unix(0, ca).UTC()
		snap.Hooks = append(snap.Hooks, h)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if rows, err = db.Query(`SELECT id, url, secret FROM hook_secrets`); err != nil {
		return err
	}
	for rows.Next() {
		var id string
		var v engine.HookSecret
		if err := rows.Scan(&id, &v.URL, &v.Secret); err != nil {
			rows.Close()
			return err
		}
		if snap.HookSecrets == nil {
			snap.HookSecrets = map[string]engine.HookSecret{}
		}
		snap.HookSecrets[id] = v
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if rows, err = db.Query(`SELECT id, cursor, cursor_ts, failing_since, last_error FROM hook_status`); err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var v engine.HookStatus
		var ts, fs int64
		if err := rows.Scan(&id, &v.Cursor, &ts, &fs, &v.LastError); err != nil {
			return err
		}
		v.CursorTS, v.FailingSince = fromNano(ts), fromNano(fs)
		if snap.HookStatus == nil {
			snap.HookStatus = map[string]engine.HookStatus{}
		}
		snap.HookStatus[id] = v
	}
	return rows.Err()
}
