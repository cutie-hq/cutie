// Package blob stores file bytes (attachments) outside the engine: never in
// RAM whole and never in the event log. Every Put stores a new, immutable
// object under a random name, even for bytes the workspace already holds:
// there is no dedupe, so each object belongs to exactly one attachment and
// can be deleted with it. Callers write the object first and the event that
// references it second, so a crash leaves a stray object, never a dangling
// reference.
//
// The default backend is FS, a directory under the data dir. The interface
// carries no filesystem assumptions (no paths, no URLs) so other backends
// such as S3 implement it unchanged.
package blob

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
)

// Store keeps immutable objects per workspace, each under a name Put chose.
type Store interface {
	// Put streams r into a new object and returns its name, with the
	// sha256 and size computed while streaming. Every call stores a new
	// object, whatever it holds. A failed or cancelled Put leaves nothing
	// visible.
	Put(ctx context.Context, ws string, r io.Reader) (Info, error)
	// Get opens an object and returns its size; ErrNotFound if absent. The
	// caller closes it.
	Get(ctx context.Context, ws, object string) (io.ReadCloser, int64, error)
	// Delete removes an object. Deleting an absent object is not an error.
	Delete(ctx context.Context, ws, object string) error
	// Exists reports whether the workspace holds the object.
	Exists(ctx context.Context, ws, object string) (bool, error)
}

// Info describes a stored object: its name (Object), and the sha256
// (lowercase hex) and size of its bytes.
type Info struct {
	Object string
	SHA256 string
	Size   int64
}

// ErrNotFound is returned by Get for an object the workspace doesn't hold.
var ErrNotFound = errors.New("blob: not found")

// ErrInvalid wraps a malformed workspace id or object name.
var ErrInvalid = errors.New("blob: invalid")

// objectLen is the length of an object name: 128 random bits in hex.
const objectLen = 32

// newObject returns a fresh object name. 128 random bits never collide in
// practice, so a Put never overwrites another object.
func newObject() (string, error) {
	b := make([]byte, objectLen/2)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// checkWS accepts a workspace id: 1-64 of a-z 0-9 - _ ., not "." or "..".
func checkWS(ws string) error {
	if ws == "" || len(ws) > 64 || ws == "." || ws == ".." {
		return fmt.Errorf("%w workspace %q", ErrInvalid, ws)
	}
	for _, r := range ws {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return fmt.Errorf("%w workspace %q", ErrInvalid, ws)
		}
	}
	return nil
}

// checkObject accepts an object name as newObject makes them: 32 lowercase
// hex digits.
func checkObject(object string) error {
	if len(object) != objectLen {
		return fmt.Errorf("%w object %q", ErrInvalid, object)
	}
	for _, r := range object {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return fmt.Errorf("%w object %q", ErrInvalid, object)
		}
	}
	return nil
}

// ctxReader fails a Read once ctx is done, so a cancelled request stops a
// Put between chunks.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
