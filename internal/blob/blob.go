// Package blob stores file bytes (attachments) outside the engine: never in
// RAM whole and never in the event log. Blobs are immutable and
// content-addressed by sha256 within a workspace. Callers write the blob
// first and the event that references it second, so a crash leaves an
// orphan, never a dangling reference.
//
// The default backend is FS, a directory under the data dir. The interface
// carries no filesystem assumptions (no paths, no URLs) so other backends
// such as S3 implement it unchanged.
package blob

import (
	"context"
	"errors"
	"fmt"
	"io"
)

// Store keeps immutable, content-addressed blobs per workspace.
type Store interface {
	// Put streams r into the store and returns its sha256 and size, both
	// computed while streaming. Content the workspace already holds is
	// not written again. A failed or cancelled Put leaves nothing visible.
	Put(ctx context.Context, ws string, r io.Reader) (Info, error)
	// Get opens a blob; ErrNotFound if absent. The caller closes it.
	Get(ctx context.Context, ws, sum string) (io.ReadCloser, Info, error)
	// Delete removes a blob. Deleting an absent blob is not an error.
	Delete(ctx context.Context, ws, sum string) error
	// Exists reports whether the workspace holds the blob.
	Exists(ctx context.Context, ws, sum string) (bool, error)
}

// Info identifies a blob: SHA256 is lowercase hex.
type Info struct {
	SHA256 string
	Size   int64
}

// ErrNotFound is returned by Get for a blob the workspace doesn't hold.
var ErrNotFound = errors.New("blob: not found")

// ErrInvalid wraps a malformed workspace id or sum.
var ErrInvalid = errors.New("blob: invalid")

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

// checkSum accepts a sha256 as 64 lowercase hex digits.
func checkSum(sum string) error {
	if len(sum) != 64 {
		return fmt.Errorf("%w sum %q", ErrInvalid, sum)
	}
	for _, r := range sum {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return fmt.Errorf("%w sum %q", ErrInvalid, sum)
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
