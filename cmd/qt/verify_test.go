package main

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/engine"
	"github.com/brendanstennett/quick-ticket/internal/model"
	"github.com/brendanstennett/quick-ticket/internal/store"
)

// verify checks each attachment's stored object, which is never on the
// wire: a projection row whose object differs from the event log fails.
func TestVerifyAttachmentObject(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	snap, idem, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	tn := engine.Open("w", engine.NewState(snap), db, engine.Options{Idem: idem})
	root := model.Actor{Workspace: "w", Name: "root", Scope: model.ScopeAdmin}
	if _, err := tn.Do(context.Background(), root, "", func(tx *engine.Tx) (any, error) {
		if _, err := tx.CreateProject(&engine.ProjectInput{Prefix: "T", Name: "Main"}); err != nil {
			return nil, err
		}
		if _, err := tx.Create(&engine.CreateInput{Title: "x"}); err != nil {
			return nil, err
		}
		return tx.Attach(1, engine.AttachInput{Name: "a.log", ContentType: "text/plain", Size: 1, SHA256: strings.Repeat("0", 64), Object: "o-a"})
	}); err != nil {
		t.Fatal(err)
	}
	tn.Close()
	db.Close()

	if err := verify(path); err != nil {
		t.Fatalf("verify: %v", err)
	}
	raw, err := sql.Open("sqlite3", "file:"+path+"?_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`UPDATE attachments SET object = 'o-tampered'`); err != nil {
		t.Fatal(err)
	}
	if err := verify(path); err == nil || !strings.Contains(err.Error(), "MISMATCH") {
		t.Fatalf("verify with a tampered object: %v", err)
	}
}

// verify compares the hooks projection with replay, skips the side tables
// (cursor, secret), and checks each hook's URL matches the fingerprint its
// events recorded (T-101).
func TestVerifyHooks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	snap, idem, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	tn := engine.Open("w", engine.NewState(snap), db, engine.Options{Idem: idem})
	root := model.Actor{Workspace: "w", Name: "root", Scope: model.ScopeAdmin}
	if _, err := tn.Do(context.Background(), root, "", func(tx *engine.Tx) (any, error) {
		if _, err := tx.CreateHook("h_1", "https://example.com/in", "sec", engine.HookFilter{}, 0, time.Time{}); err != nil {
			return nil, err
		}
		return nil, tx.SetHookStatus("h_1", engine.HookStatus{Cursor: 1})
	}); err != nil {
		t.Fatal(err)
	}
	tn.Close()
	db.Close()

	if err := verify(path); err != nil {
		t.Fatalf("verify: %v", err)
	}
	raw, err := sql.Open("sqlite3", "file:"+path+"?_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	exec := func(q string) {
		t.Helper()
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE hook_status SET cursor = 99`) // not a projection: ignored
	if err := verify(path); err != nil {
		t.Fatalf("verify after a cursor write: %v", err)
	}
	exec(`UPDATE hook_secrets SET url = 'https://evil.example/'`)
	if err := verify(path); err == nil || !strings.Contains(err.Error(), "url_sha256") {
		t.Fatalf("verify with a swapped URL: %v", err)
	}
	exec(`UPDATE hook_secrets SET url = 'https://example.com/in'`)
	exec(`UPDATE hooks SET enabled = 0`)
	if err := verify(path); err == nil || !strings.Contains(err.Error(), "MISMATCH") {
		t.Fatalf("verify with a tampered projection: %v", err)
	}
}
