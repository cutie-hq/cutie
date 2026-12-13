package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/cutie-hq/cutie/internal/blob"
	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/model"
)

// MaxAttachmentBytes is the per-file upload limit. A variable so tests can
// lower it.
var MaxAttachmentBytes int64 = 100 << 20

// SignedURLTTL is how long a signed attachment URL works.
const SignedURLTTL = 10 * time.Minute

// timeNow is the clock signed URLs are issued and checked against (tests
// move it).
var timeNow = time.Now

var errTooLarge = errors.New("upload over the per-file limit")

func tooLarge() error {
	return model.Errf(model.CodeTooLarge, "file larger than %d MiB", MaxAttachmentBytes>>20).
		WithHint("attachments are limited to " + strconv.FormatInt(MaxAttachmentBytes>>20, 10) + " MiB per file")
}

// capReader fails once more than max bytes have been read, so a Put of an
// oversize body aborts (leaving nothing stored) instead of storing a
// truncated file. readErr records a failure of the body itself (a client
// that hung up) as opposed to the store's.
type capReader struct {
	r       io.Reader
	n, max  int64
	readErr bool
}

func (c *capReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	if c.n > c.max {
		return 0, errTooLarge
	}
	if err != nil && err != io.EOF {
		c.readErr = true
	}
	return n, err
}

// attachmentType picks the stored content type: the request's, unless it
// is missing, unparseable (ParseMediaType also takes a bare token such as
// "png", so a type/subtype is required) or curl's form default, then the
// name's extension, then application/octet-stream.
func attachmentType(header, name string) string {
	if mt, params, err := mime.ParseMediaType(header); err == nil && strings.Contains(mt, "/") && mt != "application/x-www-form-urlencoded" {
		if t := mime.FormatMediaType(mt, params); t != "" && len(t) <= 255 {
			return t
		}
	}
	if t := mime.TypeByExtension(path.Ext(name)); t != "" {
		return t
	}
	return "application/octet-stream"
}

// Upload streams body into a new blob store object and records it on
// ticket id. The object is written first and the event second, so a crash
// leaves a stray object, never an attachment without bytes. size is the
// declared length (-1 if unknown).
func (s *Service) Upload(ctx context.Context, a model.Actor, id, name, ctype string, body io.Reader, size int64, idem string) (engine.Result, error) {
	h, err := s.handle(ctx, a, model.ScopeWrite)
	if err != nil {
		return engine.Result{}, err
	}
	if s.Blobs == nil {
		return engine.Result{}, model.Errf(model.CodeUnavailable, "attachments are not configured on this server")
	}
	if err := engine.CheckAttachmentName(name); err != nil {
		return engine.Result{}, err
	}
	// Fail fast, before reading any bytes, on a ticket that isn't there.
	if err := h.Tenant.Read(func(st *engine.State) error { _, err := st.Resolve(id); return err }); err != nil {
		return engine.Result{}, err
	}
	if size > MaxAttachmentBytes {
		return engine.Result{}, tooLarge()
	}
	cr := &capReader{r: body, max: MaxAttachmentBytes}
	info, err := s.Blobs.Put(ctx, a.Workspace, cr)
	switch {
	case errors.Is(err, errTooLarge):
		return engine.Result{}, tooLarge()
	case err != nil && cr.readErr:
		return engine.Result{}, model.Invalid("upload interrupted: %v", err).WithHint("retry the upload")
	case err != nil:
		return engine.Result{}, err
	}
	in := engine.AttachInput{Name: name, ContentType: ctype, Size: info.Size, SHA256: info.SHA256, Object: info.Object}
	res, err := h.Tenant.Do(ctx, a, idem, s.gate(a, func(tx *engine.Tx) (any, error) {
		n, err := tx.Resolve(id)
		if err != nil {
			return nil, err
		}
		return tx.Attach(n, in)
	}))
	// The object is certainly unreferenced when the key replayed an earlier
	// upload (a repeated signed URL) or the command refused it (a
	// *model.Error, rolled back: the per-ticket cap, a deleted ticket). A
	// cancelled or closed tenant may still commit it, so it stays then
	// (ErrClosed is a *model.Error too, hence the explicit check).
	var me *model.Error
	if res.Replay != nil || errors.As(err, &me) && !errors.Is(err, engine.ErrClosed) {
		s.deleteObjects(ctx, a.Workspace, []string{info.Object})
	}
	return res, err
}

// OpenAttachment opens attachment att on ticket id for reading. The caller
// closes the reader.
func (s *Service) OpenAttachment(ctx context.Context, a model.Actor, id string, att uint64) (io.ReadCloser, int64, model.Attachment, error) {
	h, err := s.handle(ctx, a, model.ScopeRead)
	if err != nil {
		return nil, 0, model.Attachment{}, err
	}
	if s.Blobs == nil {
		return nil, 0, model.Attachment{}, model.Errf(model.CodeUnavailable, "attachments are not configured on this server")
	}
	var m model.Attachment
	if err := h.Tenant.Read(func(st *engine.State) error {
		n, err := st.Resolve(id)
		if err != nil {
			return err
		}
		var ok bool
		if m, ok = st.Attachment(n, att); !ok {
			return model.NotFound("attachment %d not found on %s", att, id)
		}
		return nil
	}); err != nil {
		return nil, 0, model.Attachment{}, err
	}
	rc, size, err := s.Blobs.Get(ctx, a.Workspace, m.Object)
	if errors.Is(err, blob.ErrNotFound) || errors.Is(err, blob.ErrInvalid) {
		return nil, 0, model.Attachment{}, model.NotFound("attachment %d's file is missing from the blob store", att)
	}
	if err != nil {
		return nil, 0, model.Attachment{}, err
	}
	return rc, size, m, nil
}

// serveBlob is the one place that decides how an attachment's bytes reach
// the client. Every download goes through it. A seekable reader (the FS
// store) gets http.ServeContent, with Range and conditional requests; any
// other (S3's network stream) is streamed whole with Content-Length.
//
// The headers keep an uploaded file from running on this origin: it is
// always a download (Content-Disposition: attachment), never sniffed into
// another type, sandboxed if a browser renders it anyway, and never a
// script (servedType).
func serveBlob(w http.ResponseWriter, r *http.Request, rc io.ReadCloser, size int64, a model.Attachment) {
	defer rc.Close()
	hd := w.Header()
	hd.Set("Content-Type", servedType(a.ContentType))
	hd.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": a.Name}))
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	hd.Set("Cache-Control", "private, max-age=31536000, immutable")
	hd.Set("ETag", `"`+a.SHA256+`"`)
	if rs, ok := rc.(io.ReadSeeker); ok {
		http.ServeContent(w, r, "", a.CreatedAt, rs)
		return
	}
	if match := r.Header.Get("If-None-Match"); match != "" && strings.Contains(match, `"`+a.SHA256+`"`) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	hd.Set("Content-Length", strconv.FormatInt(size, 10))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, rc)
	}
}

// scriptTypes are the JavaScript MIME type essences (WHATWG MIME Sniffing):
// under nosniff, the only types a browser runs as a script or worker.
var scriptTypes = map[string]bool{
	"application/ecmascript": true, "application/javascript": true,
	"application/x-ecmascript": true, "application/x-javascript": true,
	"text/ecmascript": true, "text/javascript": true,
	"text/javascript1.0": true, "text/javascript1.1": true, "text/javascript1.2": true,
	"text/javascript1.3": true, "text/javascript1.4": true, "text/javascript1.5": true,
	"text/jscript": true, "text/livescript": true,
	"text/x-ecmascript": true, "text/x-javascript": true,
}

// servedType is the Content-Type a download goes out with: the stored one,
// except that a JavaScript type goes as text/plain. The web app's CSP allows
// script-src 'self', and attachments are same-origin, so an uploaded script
// served as one would get past it (T-214).
func servedType(ct string) string {
	essence, _, _ := strings.Cut(ct, ";")
	if scriptTypes[strings.ToLower(strings.TrimSpace(essence))] {
		return "text/plain"
	}
	return ct
}

// --- signed URLs ------------------------------------------------------------

// SignedURL is a short-lived link that works without a token.
type SignedURL struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// claims is what a signed URL grants: one method on one ticket (and, for a
// download, one attachment), acting as the principal that asked for it.
type claims struct {
	M string `json:"m"`           // PUT (upload) or GET (download)
	W string `json:"w"`           // workspace
	T string `json:"t"`           // ticket id
	A uint64 `json:"a,omitempty"` // attachment (download)
	P string `json:"p"`           // principal
	N string `json:"n,omitempty"` // file name (upload)
	C string `json:"c,omitempty"` // content type (upload; empty: derive it)
	E int64  `json:"e"`           // expiry, unix seconds
	J string `json:"j,omitempty"` // nonce (upload): makes the URL single-use
}

// CanSign reports whether this server can issue signed URLs. Local boards
// can't: they have no control DB, and their socket isn't reachable by URL.
func (s *Service) CanSign() bool { return s.Ctl != nil }

func (s *Service) sign(c claims) (string, error) {
	key, err := s.Ctl.SigningKey()
	if err != nil {
		return "", err
	}
	body, _ := json.Marshal(c)
	p := base64.RawURLEncoding.EncodeToString(body)
	m := hmac.New(sha256.New, key)
	m.Write([]byte("v1." + p))
	return "v1." + p + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil)), nil
}

var errBadLink = model.Errf(model.CodeUnauthorized, "link expired or invalid").
	WithHint("ask for a new one (attach_file or get_attachment); links last 10 minutes")

func (s *Service) verify(tok, method string) (claims, error) {
	if s.Ctl == nil {
		return claims{}, errBadLink
	}
	rest, ok := strings.CutPrefix(tok, "v1.")
	if !ok {
		return claims{}, errBadLink
	}
	p, mac, ok := strings.Cut(rest, ".")
	if !ok {
		return claims{}, errBadLink
	}
	got, err := base64.RawURLEncoding.DecodeString(mac)
	if err != nil {
		return claims{}, errBadLink
	}
	key, err := s.Ctl.SigningKey()
	if err != nil {
		return claims{}, err
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte("v1." + p))
	if !hmac.Equal(got, m.Sum(nil)) {
		return claims{}, errBadLink
	}
	body, err := base64.RawURLEncoding.DecodeString(p)
	if err != nil {
		return claims{}, errBadLink
	}
	var c claims
	if err := json.Unmarshal(body, &c); err != nil || c.M != method || timeNow().Unix() >= c.E {
		return claims{}, errBadLink
	}
	return c, nil
}

// UploadURL issues a single-use URL that uploads one file to ticket id as
// a. base is the scheme and host the caller reached this server on.
func (s *Service) UploadURL(ctx context.Context, a model.Actor, base, id, name, ctype string) (*SignedURL, error) {
	h, err := s.handle(ctx, a, model.ScopeWrite)
	if err != nil {
		return nil, err
	}
	if err := engine.CheckAttachmentName(name); err != nil {
		return nil, err
	}
	// As the upload route treats its Content-Type: a type that doesn't
	// parse falls back to the name's.
	if ctype != "" {
		ctype = attachmentType(ctype, name)
	}
	var canon string
	if err := h.Tenant.Read(func(st *engine.State) error {
		n, err := st.Resolve(id)
		if err != nil {
			return err
		}
		v, err := st.Get(n, 0)
		canon = v.ID
		return err
	}); err != nil {
		return nil, err
	}
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	exp := timeNow().Add(SignedURLTTL).Truncate(time.Second)
	tok, err := s.sign(claims{M: http.MethodPut, W: a.Workspace, T: canon, P: a.Name, N: name, C: ctype, E: exp.Unix(), J: hex.EncodeToString(nonce)})
	if err != nil {
		return nil, err
	}
	return &SignedURL{URL: base + "/v1/signed/" + tok, ExpiresAt: exp.UTC()}, nil
}

// DownloadURL issues a URL that downloads attachment att of ticket id.
// It works any number of times until it expires.
func (s *Service) DownloadURL(ctx context.Context, a model.Actor, base, id string, att uint64) (*SignedURL, error) {
	h, err := s.handle(ctx, a, model.ScopeRead)
	if err != nil {
		return nil, err
	}
	var canon string
	if err := h.Tenant.Read(func(st *engine.State) error {
		n, err := st.Resolve(id)
		if err != nil {
			return err
		}
		if _, ok := st.Attachment(n, att); !ok {
			return model.NotFound("attachment %d not found on %s", att, id)
		}
		v, err := st.Get(n, 0)
		canon = v.ID
		return err
	}); err != nil {
		return nil, err
	}
	exp := timeNow().Add(SignedURLTTL).Truncate(time.Second)
	tok, err := s.sign(claims{M: http.MethodGet, W: a.Workspace, T: canon, A: att, P: a.Name, E: exp.Unix()})
	if err != nil {
		return nil, err
	}
	return &SignedURL{URL: base + "/v1/signed/" + tok, ExpiresAt: exp.UTC()}, nil
}

// --- handlers -----------------------------------------------------------------

type attachQuery struct {
	Name string `query:"name" jsonschema:"file name to store: 1-255 bytes, no path separators"`
}

func (s *Server) uploadAttachment(w http.ResponseWriter, r *http.Request) error {
	name := r.URL.Query().Get("name")
	res, err := s.Svc.Upload(r.Context(), actor(r), r.PathValue("id"), name,
		attachmentType(r.Header.Get("Content-Type"), name), r.Body, r.ContentLength, idem(r))
	if err != nil {
		return err
	}
	writeResult(w, http.StatusCreated, res)
	return nil
}

func attachmentID(r *http.Request) (uint64, error) {
	id, err := strconv.ParseUint(r.PathValue("attachment"), 10, 64)
	if err != nil || id == 0 {
		return 0, model.Invalid("attachment must be an attachment id (a positive number)")
	}
	return id, nil
}

func (s *Server) downloadAttachment(w http.ResponseWriter, r *http.Request) error {
	att, err := attachmentID(r)
	if err != nil {
		return err
	}
	rc, size, a, err := s.Svc.OpenAttachment(r.Context(), actor(r), r.PathValue("id"), att)
	if err != nil {
		return err
	}
	serveBlob(w, r, rc, size, a)
	return nil
}

func (s *Server) removeAttachment(w http.ResponseWriter, r *http.Request) error {
	if err := decode(r, &struct{}{}); err != nil {
		return err
	}
	att, err := attachmentID(r)
	if err != nil {
		return err
	}
	res, err := s.Svc.Write(r.Context(), actor(r), model.ScopeWrite, idem(r), byID(r, func(tx *engine.Tx, n uint32) (any, error) {
		return tx.Detach(n, att)
	}))
	if err != nil {
		return err
	}
	writeResult(w, http.StatusOK, res)
	return nil
}

// signedUpload is an upload authorised by a signed URL instead of a token.
// The URL's nonce is the idempotency key, so a second PUT to the same URL
// (a retry) gets the first upload's result instead of a second attachment.
func (s *Server) signedUpload(w http.ResponseWriter, r *http.Request) error {
	c, err := s.Svc.verify(r.PathValue("token"), http.MethodPut)
	if err != nil {
		return err
	}
	ctype := c.C
	if ctype == "" {
		ctype = attachmentType(r.Header.Get("Content-Type"), c.N)
	}
	a := model.Actor{Workspace: c.W, Name: c.P, Scope: model.ScopeWrite}
	res, err := s.Svc.Upload(r.Context(), a, c.T, c.N, ctype, r.Body, r.ContentLength, "PUT /v1/signed\x00"+c.J)
	if err != nil {
		return err
	}
	writeResult(w, http.StatusCreated, res)
	return nil
}

func (s *Server) signedDownload(w http.ResponseWriter, r *http.Request) error {
	c, err := s.Svc.verify(r.PathValue("token"), http.MethodGet)
	if err != nil {
		return err
	}
	a := model.Actor{Workspace: c.W, Name: c.P, Scope: model.ScopeRead}
	rc, size, m, err := s.Svc.OpenAttachment(r.Context(), a, c.T, c.A)
	if err != nil {
		return err
	}
	serveBlob(w, r, rc, size, m)
	return nil
}
