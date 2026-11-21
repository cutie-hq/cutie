package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
			s, _, err := openBlobs(context.Background(), t.TempDir(), tc.bucket, tc.pathStyle)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, %v; want error containing %q", s, err, tc.want)
			}
		})
	}
}

// With no AWS credentials the filesystem store is used, as before T-82.
func TestOpenBlobsDefaultFS(t *testing.T) {
	blobEnv(t, "AWS_REGION", "us-east-1", "AWS_ENDPOINT_URL", "http://127.0.0.1:1")
	data := t.TempDir()
	s, attrs, err := openBlobs(context.Background(), data, "", false)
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
