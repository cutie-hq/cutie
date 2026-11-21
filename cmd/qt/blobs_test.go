package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brendanstennett/quick-ticket/internal/blob"
)

// blobEnv clears every AWS setting that could pick or configure the blob
// store, including the developer's ~/.aws files, then applies kv.
func blobEnv(t *testing.T, kv ...string) {
	t.Helper()
	empty := filepath.Join(t.TempDir(), "empty")
	os.WriteFile(empty, nil, 0o600)
	for _, k := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_REGION",
		"AWS_DEFAULT_REGION", "AWS_PROFILE", "AWS_ENDPOINT_URL", "AWS_ENDPOINT_URL_S3"} {
		t.Setenv(k, "")
	}
	t.Setenv("AWS_CONFIG_FILE", empty)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", empty)
	for i := 0; i < len(kv); i += 2 {
		t.Setenv(kv[i], kv[i+1])
	}
}

// Every refusal fires before any network call, so none needs a server.
func TestOpenBlobsStartupErrors(t *testing.T) {
	both := []string{"AWS_ACCESS_KEY_ID", "k", "AWS_SECRET_ACCESS_KEY", "s"}
	for _, tc := range []struct {
		name      string
		env       []string
		bucket    string
		pathStyle bool
		want      string
	}{
		{"key only", []string{"AWS_ACCESS_KEY_ID", "k"}, "b", false, "must both be set"},
		{"secret only", []string{"AWS_SECRET_ACCESS_KEY", "s"}, "b", false, "must both be set"},
		{"no bucket", both, "", false, "needs a bucket: --blob-bucket or QT_BLOB_BUCKET"},
		{"bucket without credentials", nil, "b", false, "needs AWS_ACCESS_KEY_ID"},
		{"path style without credentials", nil, "", true, "needs AWS_ACCESS_KEY_ID"},
		{"no region", append(both, "AWS_ENDPOINT_URL", "http://127.0.0.1:1"), "b", true, "set AWS_REGION"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			blobEnv(t, tc.env...)
			_, _, err := checkBlobs(context.Background(), t.TempDir(), tc.bucket, tc.pathStyle)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v; want error containing %q", err, tc.want)
			}
		})
	}
}

// With no AWS credentials the filesystem store is used, as before T-82.
// Checking creates nothing; open does.
func TestOpenBlobsDefaultFS(t *testing.T) {
	blobEnv(t, "AWS_REGION", "us-east-1", "AWS_ENDPOINT_URL", "http://127.0.0.1:1")
	data := t.TempDir()
	open, attrs, err := checkBlobs(context.Background(), data, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(data, "blobs")); !os.IsNotExist(err) {
		t.Fatalf("checkBlobs touched the data directory: %v", err)
	}
	s, err := open()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.(*blob.FS); !ok {
		t.Fatalf("store %T, want *blob.FS", s)
	}
	if _, err := os.Stat(filepath.Join(data, "blobs")); err != nil {
		t.Fatal(err)
	}
	if attrs[1] != "fs" {
		t.Fatalf("attrs %v", attrs)
	}
}

// A deploy's new server whose S3 bucket is unreachable fails before it
// listens or waits for the writer lock: it never reports ready, so the
// rollout keeps the old server, and it leaves the old server's upload
// spool alone.
func TestServeChecksS3BeforeHandoff(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	old := startServe(t, data)
	old.waitReady(t)
	spool := filepath.Join(data, "blobs-spool")
	inflight := filepath.Join(spool, ".tmp-inflight")
	if err := os.MkdirAll(spool, 0o750); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(inflight, []byte("an upload in flight"), 0o600)

	empty := filepath.Join(t.TempDir(), "empty")
	os.WriteFile(empty, nil, 0o600)
	next := startServeEnv(t, data, []string{
		"AWS_ACCESS_KEY_ID=k", "AWS_SECRET_ACCESS_KEY=s", "AWS_REGION=us-east-1",
		"AWS_ENDPOINT_URL=http://" + freeAddr(t), "AWS_ENDPOINT_URL_S3=", "AWS_MAX_ATTEMPTS=1",
		"AWS_PROFILE=", "AWS_CONFIG_FILE=" + empty, "AWS_SHARED_CREDENTIALS_FILE=" + empty,
	}, "--blob-bucket", "qt-blobs", "--s3-path-style")
	select {
	case <-next.exited:
	case <-time.After(15 * time.Second):
		t.Fatalf("new server did not fail on an unreachable bucket:\n%s", next.logs())
	}
	logs := next.logs()
	if next.cmd.ProcessState.ExitCode() == 0 || !strings.Contains(logs, "s3 blob store") {
		t.Fatalf("exit %d, want the S3 error:\n%s", next.cmd.ProcessState.ExitCode(), logs)
	}
	if strings.Contains(logs, "waiting for it to hand over") {
		t.Fatalf("new server waited for the lock before checking S3:\n%s", logs)
	}
	if _, err := os.Stat(inflight); err != nil {
		t.Fatalf("the running server's spool file is gone: %v", err)
	}
	if code, body := old.get("/readyz"); code != 200 {
		t.Fatalf("old server readyz = %d %q", code, body)
	}
}
