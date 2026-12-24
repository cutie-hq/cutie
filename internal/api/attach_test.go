package api_test

import (
	"context"
	"database/sql"
	"io"
	"io/fs"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cutie-hq/cutie/internal/api"
	"github.com/cutie-hq/cutie/internal/blob"
	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/model"
)

// blobFiles counts the complete objects the workspace holds (not .tmp-*).
func (e *env) blobFiles() int {
	e.t.Helper()
	n := 0
	_ = filepath.WalkDir(filepath.Join(e.dir, "blobs", e.ws), func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.HasPrefix(d.Name(), ".tmp-") {
			n++
		}
		return nil
	})
	return n
}

func TestAttachmentHTTP(t *testing.T) {
	e := newEnv(t)
	e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "x"})

	r := e.do(e.agent, "PUT", "/v1/tickets/T-1/attachments?name=page.html", "<script>alert(1)</script>")
	if r.code != 201 || r.body["id"] != "T-1" || r.body["attachment"] != float64(1) {
		t.Fatalf("upload: %d %s", r.code, r.raw)
	}
	// An explicit Content-Type wins; curl's form default doesn't.
	if r := e.do(e.agent, "PUT", "/v1/tickets/T-1/attachments?name=a.log", "abc", "Content-Type", "text/x-log"); r.code != 201 {
		t.Fatalf("typed upload: %d %s", r.code, r.raw)
	}
	if r := e.do(e.agent, "PUT", "/v1/tickets/T-1/attachments?name=b", "abc", "Content-Type", "application/x-www-form-urlencoded"); r.code != 201 {
		t.Fatalf("form upload: %d %s", r.code, r.raw)
	}
	// Nor does a bare token that isn't a type/subtype.
	if r := e.do(e.agent, "PUT", "/v1/tickets/T-1/attachments?name=c", "abc", "Content-Type", "png"); r.code != 201 {
		t.Fatalf("token-typed upload: %d %s", r.code, r.raw)
	}
	if e.blobFiles() != 4 { // a.log and b hold the same bytes, in two objects
		t.Fatalf("blobs = %d, want 4", e.blobFiles())
	}
	r = e.do(e.read, "GET", "/v1/tickets/T-1?fields=attachments", nil)
	atts, _ := r.body["attachments"].([]any)
	if len(atts) != 4 {
		t.Fatalf("attachments: %s", r.raw)
	}
	types := []string{}
	for _, a := range atts {
		types = append(types, a.(map[string]any)["content_type"].(string))
	}
	if strings.Join(types, " ") != "text/html; charset=utf-8 text/x-log application/octet-stream application/octet-stream" {
		t.Fatalf("content types %v", types)
	}
	first := atts[0].(map[string]any)
	if first["name"] != "page.html" || first["size"] != float64(25) || first["author"] != "agent-1" || len(first["sha256"].(string)) != 64 {
		t.Fatalf("metadata %v", first)
	}
	// Not in the default read.
	if r := e.do(e.read, "GET", "/v1/tickets/T-1", nil); strings.Contains(r.raw, "attachments") {
		t.Fatalf("default read has attachments: %s", r.raw)
	}

	// Download: always an attachment, never sniffed, sandboxed.
	r = e.do(e.read, "GET", "/v1/tickets/T-1/attachments/1", nil)
	h := r.header
	if r.code != 200 || r.raw != "<script>alert(1)</script>" ||
		h.Get("Content-Disposition") != "attachment; filename=page.html" ||
		h.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.HasPrefix(h.Get("Content-Security-Policy"), "sandbox") ||
		h.Get("ETag") != `"`+first["sha256"].(string)+`"` ||
		h.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("download: %d %q %v", r.code, r.raw, h)
	}
	// The FS store is seekable: Range and conditional requests work.
	if r := e.do(e.read, "GET", "/v1/tickets/T-1/attachments/1", nil, "Range", "bytes=0-7"); r.code != 206 || r.raw != "<script>" {
		t.Fatalf("range: %d %q", r.code, r.raw)
	}
	if r := e.do(e.read, "GET", "/v1/tickets/T-1/attachments/1", nil, "If-None-Match", h.Get("ETag")); r.code != 304 {
		t.Fatalf("if-none-match: %d", r.code)
	}
	// A name with spaces and non-ASCII is encoded, not injected.
	e.do(e.agent, "PUT", "/v1/tickets/T-1/attachments?name="+"r%C3%A9sum%C3%A9%20%22x%22.pdf", "pdf")
	if r := e.do(e.read, "GET", "/v1/tickets/T-1/attachments/5", nil); r.header.Get("Content-Disposition") != `attachment; filename*=utf-8''r%C3%A9sum%C3%A9%20%22x%22.pdf` {
		t.Fatalf("disposition %q", r.header.Get("Content-Disposition"))
	}
	// The browser downloads with its session cookie.
	if r := e.cookieDo(e.signIn(t, e.read), "GET", "/v1/tickets/T-1/attachments/1", nil); r.code != 200 {
		t.Fatalf("cookie download: %d %s", r.code, r.raw)
	}

	// Bad names, missing tickets.
	for _, q := range []string{"", "?name=", "?name=a%2Fb", "?name=..", "?name=a%0Ab"} {
		if r := e.do(e.agent, "PUT", "/v1/tickets/T-1/attachments"+q, "x"); r.code != 400 {
			t.Fatalf("name %q: %d %s", q, r.code, r.raw)
		}
	}
	if r := e.do(e.agent, "PUT", "/v1/tickets/T-9/attachments?name=a", "x"); r.code != 404 {
		t.Fatalf("missing ticket: %d", r.code)
	}

	// A retry with the same Idempotency-Key is the same attachment.
	r1 := e.do(e.agent, "PUT", "/v1/tickets/T-1/attachments?name=c.txt", "retry me", "Idempotency-Key", "k1")
	r2 := e.do(e.agent, "PUT", "/v1/tickets/T-1/attachments?name=c.txt", "retry me", "Idempotency-Key", "k1")
	if r1.raw != r2.raw || r2.header.Get("Idempotent-Replay") != "true" {
		t.Fatalf("idempotent upload: %s / %s %v", r1.raw, r2.raw, r2.header)
	}
	// The replay's bytes were stored again, then deleted: six attachments,
	// six objects.
	if e.blobFiles() != 6 {
		t.Fatalf("blobs after replayed upload = %d, want 6", e.blobFiles())
	}

	// Remove deletes the attachment's object, and only its own: b (3) keeps
	// the bytes it shared with a.log (2).
	if r := e.do(e.agent, "DELETE", "/v1/tickets/T-1/attachments/1", nil); r.code != 200 || r.body["attachment"] != float64(1) || r.body["deleted"] != true {
		t.Fatalf("remove: %d %s", r.code, r.raw)
	}
	if r := e.do(e.agent, "DELETE", "/v1/tickets/T-1/attachments/2", nil); r.code != 200 {
		t.Fatalf("remove: %d %s", r.code, r.raw)
	}
	if e.blobFiles() != 4 {
		t.Fatalf("blobs after removing two = %d, want 4", e.blobFiles())
	}
	if r := e.do(e.read, "GET", "/v1/tickets/T-1/attachments/1", nil); r.code != 404 {
		t.Fatalf("removed download: %d", r.code)
	}
	if r := e.do(e.read, "GET", "/v1/tickets/T-1/attachments/3", nil); r.code != 200 || r.raw != "abc" {
		t.Fatalf("same bytes after the other's removal: %d %q", r.code, r.raw)
	}
	r = e.do(e.read, "GET", "/v1/changes?since=0&types=attachment.added,attachment.removed", nil)
	if evs, _ := r.body["events"].([]any); len(evs) != 8 {
		t.Fatalf("attachment events: %s", r.raw)
	}
}

// eventFirst fails the test if an object is deleted while a live
// attachment still references it: the delete must follow the commit.
type eventFirst struct {
	blob.Store
	e       *env
	deleted []string
}

func (s *eventFirst) Delete(ctx context.Context, ws, object string) error {
	a, _ := s.e.svc.Ctl.Authenticate(s.e.read)
	_, _ = s.e.svc.Read(ctx, a, func(st *engine.State) (any, error) {
		for _, as := range st.Snapshot().Attachments {
			for _, att := range as {
				if att.Object == object {
					s.e.t.Errorf("object of live attachment %d deleted", att.ID)
				}
			}
		}
		return nil, nil
	})
	s.deleted = append(s.deleted, object)
	return s.Store.Delete(ctx, ws, object)
}

// Removing an attachment or deleting its ticket deletes the stored
// objects once the event has committed; a replay deletes nothing more, and
// an upload the engine refuses leaves no object behind.
func TestAttachmentObjects(t *testing.T) {
	e := newEnv(t)
	st := &eventFirst{Store: e.svc.Blobs, e: e}
	e.svc.Blobs = st
	e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "x"})
	e.do(e.agent, "PUT", "/v1/tickets/T-1/attachments?name=a", "same")
	e.do(e.agent, "PUT", "/v1/tickets/T-1/attachments?name=b", "same")
	if r := e.do(e.agent, "DELETE", "/v1/tickets/T-1/attachments/1", nil, "Idempotency-Key", "rm1"); r.code != 200 {
		t.Fatalf("remove: %d %s", r.code, r.raw)
	}
	if r := e.do(e.agent, "DELETE", "/v1/tickets/T-1/attachments/1", nil, "Idempotency-Key", "rm1"); r.header.Get("Idempotent-Replay") != "true" {
		t.Fatalf("replayed remove: %d %s", r.code, r.raw)
	}
	if len(st.deleted) != 1 || e.blobFiles() != 1 {
		t.Fatalf("after remove: deleted %v, %d objects", st.deleted, e.blobFiles())
	}

	// Deleting the ticket deletes the objects of all its attachments.
	e.do(e.agent, "PUT", "/v1/tickets/T-1/attachments?name=c", "more")
	if r := e.do(e.admin, "DELETE", "/v1/tickets/T-1?if_version=1", nil); r.code != 200 {
		t.Fatalf("delete ticket: %d %s", r.code, r.raw)
	}
	if len(st.deleted) != 3 || e.blobFiles() != 0 {
		t.Fatalf("after ticket delete: deleted %v, %d objects", st.deleted, e.blobFiles())
	}

	// An upload past the per-ticket cap is refused after its bytes are
	// stored; they are deleted again.
	e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "full"})
	agent, _ := e.svc.Ctl.Authenticate(e.agent)
	if _, err := e.svc.Write(t.Context(), agent, model.ScopeWrite, "", func(tx *engine.Tx) (any, error) {
		for i := range engine.MaxAttachments {
			if _, err := tx.Attach(2, engine.AttachInput{Name: "f", ContentType: "text/plain", SHA256: strings.Repeat("0", 64), Object: "x" + strconv.Itoa(i)}); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	if r := e.do(e.agent, "PUT", "/v1/tickets/T-2/attachments?name=over", "bytes"); r.code != 400 {
		t.Fatalf("upload past the cap: %d %s", r.code, r.raw)
	}
	if e.blobFiles() != 0 {
		t.Fatalf("refused upload left %d objects", e.blobFiles())
	}
}

// streamOnly hides Seek from what Get returns, as S3's GetObject body does.
type streamOnly struct{ blob.Store }

func (s streamOnly) Get(ctx context.Context, ws, object string) (io.ReadCloser, int64, error) {
	rc, size, err := s.Store.Get(ctx, ws, object)
	if err != nil {
		return nil, size, err
	}
	return struct{ io.ReadCloser }{rc}, size, nil
}

// A blob that can't seek is streamed whole (no Range) with the same
// headers, and If-None-Match and HEAD still work.
func TestAttachmentDownloadStream(t *testing.T) {
	e := newEnv(t)
	e.svc.Blobs = streamOnly{e.svc.Blobs}
	e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "x"})
	e.do(e.agent, "PUT", "/v1/tickets/T-1/attachments?name=page.html", "<b>hi</b>")
	r := e.do(e.read, "GET", "/v1/tickets/T-1/attachments/1", nil, "Range", "bytes=0-1")
	h := r.header
	if r.code != 200 || r.raw != "<b>hi</b>" || h.Get("Content-Length") != "9" ||
		h.Get("Content-Disposition") != "attachment; filename=page.html" ||
		h.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.HasPrefix(h.Get("Content-Security-Policy"), "sandbox") ||
		len(h.Get("ETag")) != 66 {
		t.Fatalf("streamed download: %d %q %v", r.code, r.raw, h)
	}
	if r := e.do(e.read, "GET", "/v1/tickets/T-1/attachments/1", nil, "If-None-Match", h.Get("ETag")); r.code != 304 || r.raw != "" {
		t.Fatalf("if-none-match: %d %q", r.code, r.raw)
	}
	if r := e.do(e.read, "HEAD", "/v1/tickets/T-1/attachments/1", nil); r.code != 200 || r.raw != "" || r.header.Get("Content-Length") != "9" {
		t.Fatalf("head: %d %q %v", r.code, r.raw, r.header)
	}
}

// An uploaded script downloads as text/plain, so under nosniff no browser
// runs it from this origin, where the web app's CSP allows 'self' (T-214).
// Its metadata keeps the type it was uploaded with.
func TestAttachmentScriptServedAsText(t *testing.T) {
	e := newEnv(t)
	e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "x"})
	e.do(e.agent, "PUT", "/v1/tickets/T-1/attachments?name=x.js", "parent.pwned=1")
	e.do(e.agent, "PUT", "/v1/tickets/T-1/attachments?name=y", "parent.pwned=1", "Content-Type", "Application/X-JavaScript; charset=utf-8")
	e.do(e.agent, "PUT", "/v1/tickets/T-1/attachments?name=z.json", "{}")
	for att, want := range map[int]string{1: "text/plain", 2: "text/plain", 3: "application/json"} {
		h := e.do(e.read, "GET", "/v1/tickets/T-1/attachments/"+strconv.Itoa(att), nil).header
		if got := h.Get("Content-Type"); got != want || h.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("attachment %d: Content-Type %q (nosniff %q), want %q", att, got, h.Get("X-Content-Type-Options"), want)
		}
	}
	r := e.do(e.read, "GET", "/v1/tickets/T-1?fields=attachments", nil)
	// Windows' registry may map .js to application/javascript, which Go's
	// mime package takes in place of its own text/javascript.
	if ct := r.body["attachments"].([]any)[0].(map[string]any)["content_type"]; !strings.HasPrefix(ct.(string), "text/javascript") && !strings.HasPrefix(ct.(string), "application/javascript") {
		t.Fatalf("metadata content_type %v, want the uploaded type", ct)
	}
}

func TestAttachmentTooLarge(t *testing.T) {
	e := newEnv(t)
	e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "x"})
	old := api.MaxAttachmentBytes
	api.MaxAttachmentBytes = 1 << 20
	defer func() { api.MaxAttachmentBytes = old }()

	big := strings.Repeat("x", 1<<20+1)
	// Declared too large: refused before reading.
	if r := e.do(e.agent, "PUT", "/v1/tickets/T-1/attachments?name=big", big); r.code != 413 || r.errCode() != model.CodeTooLarge || !strings.Contains(r.raw, "hint") {
		t.Fatalf("declared: %d %s", r.code, r.raw)
	}
	// Unknown length (chunked): cut off while streaming, nothing stored.
	req, _ := http.NewRequest("PUT", e.srv.URL+"/v1/tickets/T-1/attachments?name=big", io.MultiReader(strings.NewReader(big)))
	req.Header.Set("Authorization", "Bearer "+e.agent)
	req.ContentLength = -1
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 413 {
		t.Fatalf("chunked: %d", res.StatusCode)
	}
	// Exactly the limit is fine.
	if r := e.do(e.agent, "PUT", "/v1/tickets/T-1/attachments?name=max", big[1:]); r.code != 201 {
		t.Fatalf("at the limit: %d %s", r.code, r.raw)
	}
	if e.blobFiles() != 1 {
		t.Fatalf("blobs = %d, want only the one at the limit", e.blobFiles())
	}
}

func TestSignedURLs(t *testing.T) {
	e := newEnv(t)
	e.do(e.agent, "POST", "/v1/tickets", map[string]any{"title": "x"})
	agent, _ := e.svc.Ctl.Authenticate(e.agent)
	reader, _ := e.svc.Ctl.Authenticate(e.read)
	ctx := t.Context()
	path := func(u *api.SignedURL) string { return strings.TrimPrefix(u.URL, e.srv.URL) }

	if _, err := e.svc.UploadURL(ctx, reader, e.srv.URL, "T-1", "a.txt", ""); err == nil {
		t.Fatal("a read token minted an upload URL")
	}
	if _, err := e.svc.UploadURL(ctx, agent, e.srv.URL, "T-9", "a.txt", ""); err == nil {
		t.Fatal("upload URL for a missing ticket")
	}
	up := must(e.svc.UploadURL(ctx, agent, e.srv.URL, "1", "a.txt", ""))
	if !strings.HasPrefix(up.URL, e.srv.URL+"/v1/signed/v1.") || time.Until(up.ExpiresAt) > api.SignedURLTTL {
		t.Fatalf("upload URL %+v", up)
	}
	r1 := e.do("", "PUT", path(up), "one")
	// Single-use: a second PUT (a retry) returns the first result.
	r2 := e.do("", "PUT", path(up), "two")
	if r1.code != 201 || r1.raw != r2.raw || r2.header.Get("Idempotent-Replay") != "true" {
		t.Fatalf("signed uploads: %d %s / %d %s", r1.code, r1.raw, r2.code, r2.raw)
	}
	if e.blobFiles() != 1 { // the repeat's bytes are deleted again
		t.Fatalf("blobs after a repeated signed upload = %d, want 1", e.blobFiles())
	}
	r := e.do(e.read, "GET", "/v1/tickets/T-1?fields=attachments", nil)
	if atts, _ := r.body["attachments"].([]any); len(atts) != 1 || atts[0].(map[string]any)["author"] != "agent-1" ||
		atts[0].(map[string]any)["content_type"] != "text/plain; charset=utf-8" {
		t.Fatalf("attachments after signed upload: %s", r.raw)
	}
	// A content type given for the URL is normalised as the upload route's
	// header is: one that doesn't parse falls back to the name's.
	typed := must(e.svc.UploadURL(ctx, agent, e.srv.URL, "T-1", "shot.png", "png"))
	if r := e.do("", "PUT", path(typed), "img"); r.code != 201 {
		t.Fatalf("typed signed upload: %d %s", r.code, r.raw)
	}
	r = e.do(e.read, "GET", "/v1/tickets/T-1?fields=attachments", nil)
	if atts, _ := r.body["attachments"].([]any); len(atts) != 2 || atts[1].(map[string]any)["content_type"] != "image/png" {
		t.Fatalf("typed signed upload's content type: %s", r.raw)
	}

	down := must(e.svc.DownloadURL(ctx, reader, e.srv.URL, "T-1", 1))
	for range 2 { // expiry-only: works more than once
		if r := e.do("", "GET", path(down), nil); r.code != 200 || r.raw != "one" || r.header.Get("Content-Disposition") == "" {
			t.Fatalf("signed download: %d %q", r.code, r.raw)
		}
	}
	if _, err := e.svc.DownloadURL(ctx, reader, e.srv.URL, "T-1", 9); err == nil {
		t.Fatal("download URL for a missing attachment")
	}

	// Tampered, wrong method, expired: all unauthorized.
	tok := strings.TrimPrefix(path(down), "/v1/signed/")
	parts := strings.Split(tok, ".")
	parts[1] = parts[1][:len(parts[1])-2] + "xx"
	for _, c := range []struct{ method, path string }{
		{"GET", "/v1/signed/" + strings.Join(parts, ".")},
		{"PUT", path(down)},
		{"GET", path(up)},
		{"GET", "/v1/signed/nope"},
	} {
		if r := e.do("", c.method, c.path, nil); r.code != 401 || r.errCode() != model.CodeUnauthorized {
			t.Fatalf("%s %s: %d %s", c.method, c.path, r.code, r.raw)
		}
	}
	restore := api.SetNow(func() time.Time { return time.Now().Add(api.SignedURLTTL + time.Second) })
	if r := e.do("", "GET", path(down), nil); r.code != 401 {
		t.Fatalf("expired: %d", r.code)
	}
	restore()

	// Deleting the key row rotates it: old URLs stop working, new ones work.
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(e.dir, "system.db")+"?_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`DELETE FROM keys`); err != nil {
		t.Fatal(err)
	}
	if r := e.do("", "GET", path(down), nil); r.code != 401 {
		t.Fatalf("after rotation: %d", r.code)
	}
	down = must(e.svc.DownloadURL(ctx, reader, e.srv.URL, "T-1", 1))
	if r := e.do("", "GET", path(down), nil); r.code != 200 {
		t.Fatalf("new URL after rotation: %d", r.code)
	}
}
