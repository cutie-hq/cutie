package main

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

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
