package engine

import (
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

// TestBodyLimit: a body over MaxBody is refused on create and update, with
// the hint; exactly MaxBody is accepted.
func TestBodyLimit(t *testing.T) {
	tn, _, _ := newTenant(t)
	over := strings.Repeat("x", MaxBody+1)
	tooBig := func(what string, err error) {
		t.Helper()
		var me *model.Error
		if !errors.As(err, &me) || me.Code != model.CodeInvalid ||
			me.Message != "body larger than 524288 bytes (512 KiB)" || me.Hint != "link to large logs or files instead" {
			t.Fatalf("%s over the limit: %v", what, err)
		}
	}

	_, err := do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Create(&CreateInput{Title: "big", Body: over}) })
	tooBig("create", err)

	id := create(t, tn, CreateInput{Title: "fits", Body: strings.Repeat("x", MaxBody)})
	_, err = do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Update(n(id), &UpdateInput{Body: &over}) })
	tooBig("update", err)
	fits := strings.Repeat("y", MaxBody)
	must(do(t, tn, alice, func(tx *Tx) (*WriteResult, error) { return tx.Update(n(id), &UpdateInput{Body: &fits}) }))
}

// TestReplayAcceptsOldLargeBody: the limit guards new writes only, so a body
// written under the old 1 MiB limit still replays.
func TestReplayAcceptsOldLargeBody(t *testing.T) {
	tn, p, _ := newTenant(t)
	create(t, tn, CreateInput{Title: "old"})

	big := strings.Repeat("z", 1<<20)
	rp := NewReplayer()
	for _, b := range p.batches {
		for _, e := range b.Events {
			if e.Type == model.EvTicketCreated {
				var m map[string]any
				if err := json.Unmarshal(e.Payload, &m); err != nil {
					t.Fatal(err)
				}
				m["body"] = big
				e.Payload, _ = json.Marshal(m)
			}
			if err := rp.Apply(e); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := rp.State().ticket(1); got == nil || len(got.Body) != 1<<20 {
		t.Fatalf("replayed body not kept")
	}
}

// TestWebBodyLimit pins the web UI's copy of the limit to the server's.
func TestWebBodyLimit(t *testing.T) {
	src, err := os.ReadFile("../../web/src/lib/limits.ts")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`MAX_BODY = (\d+)`).FindSubmatch(src)
	if m == nil {
		t.Fatal("MAX_BODY not found in web/src/lib/limits.ts")
	}
	if v, _ := strconv.Atoi(string(m[1])); v != MaxBody {
		t.Fatalf("web MAX_BODY = %d, engine.MaxBody = %d", v, MaxBody)
	}
}
