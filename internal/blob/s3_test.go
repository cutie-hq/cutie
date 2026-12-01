package blob

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// The S3 suite runs against a real S3-compatible server named by
// CUTIE_TEST_S3_ENDPOINT (with CUTIE_TEST_S3_KEY, CUTIE_TEST_S3_SECRET and an
// optional CUTIE_TEST_S3_REGION), and is skipped without one. CUTIE_TEST_S3_REQUIRE=1
// (CI) turns a missing or unreachable endpoint into a failure. The test
// vars are never AWS_*: those would switch every qt serve a test starts to S3.

func s3TestConfig(t *testing.T) aws.Config {
	t.Helper()
	ep := os.Getenv("CUTIE_TEST_S3_ENDPOINT")
	if ep == "" {
		if os.Getenv("CUTIE_TEST_S3_REQUIRE") == "1" {
			t.Fatal("CUTIE_TEST_S3_REQUIRE=1 but CUTIE_TEST_S3_ENDPOINT is not set")
		}
		t.Skip("CUTIE_TEST_S3_ENDPOINT not set")
	}
	region := os.Getenv("CUTIE_TEST_S3_REGION")
	if region == "" {
		region = "us-east-1"
	}
	return aws.Config{
		Region:       region,
		BaseEndpoint: aws.String(ep),
		Credentials: credentials.NewStaticCredentialsProvider(
			os.Getenv("CUTIE_TEST_S3_KEY"), os.Getenv("CUTIE_TEST_S3_SECRET"), ""),
	}
}

// newTestBucket creates a fresh bucket, retrying while the server comes
// up, and removes it and its objects when the test ends.
func newTestBucket(t *testing.T, cfg aws.Config) string {
	t.Helper()
	c := s3.NewFromConfig(cfg, func(o *s3.Options) { o.UsePathStyle = true })
	b := make([]byte, 6)
	rand.Read(b)
	bucket := "cutie-test-" + hex.EncodeToString(b)
	ctx := context.Background()
	deadline := time.Now().Add(15 * time.Second)
	for {
		_, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: &bucket})
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("create bucket at %s: %v", aws.ToString(cfg.BaseEndpoint), err)
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Cleanup(func() {
		out, err := c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: &bucket})
		if err == nil {
			for _, o := range out.Contents {
				c.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &bucket, Key: o.Key})
			}
		}
		c.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: &bucket})
	})
	return bucket
}

func newTestS3(t *testing.T) (*S3, string) {
	t.Helper()
	cfg := s3TestConfig(t)
	spool := filepath.Join(t.TempDir(), "spool")
	s, err := newS3(context.Background(), cfg, S3Config{Bucket: newTestBucket(t, cfg), PathStyle: true, SpoolDir: spool})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.OpenSpool(); err != nil {
		t.Fatal(err)
	}
	return s, spool
}

// keys lists every key in the store's bucket.
func (s *S3) keys(t *testing.T) []string {
	t.Helper()
	out, err := s.c.ListObjectsV2(context.Background(), &s3.ListObjectsV2Input{Bucket: &s.bucket})
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, o := range out.Contents {
		keys = append(keys, aws.ToString(o.Key))
	}
	return keys
}

func TestS3Store(t *testing.T) {
	s3TestConfig(t) // skip or fail once, not per subtest
	testStore(t, func(t *testing.T) backend { s, _ := newTestS3(t); return backend{s, s.keys} })
}

// Keys mirror the FS layout, and the spool is empty after a Put, good or
// failed.
func TestS3Layout(t *testing.T) {
	s, spool := newTestS3(t)
	ctx := context.Background()
	info, err := s.Put(ctx, ws, strings.NewReader("attachment"))
	if err != nil {
		t.Fatal(err)
	}
	s.Put(ctx, ws, &failAfter{r: bytes.NewReader(make([]byte, 100_000)), n: 50_000, err: errors.New("reset")})
	keys := s.keys(t)
	if want := ws + "/" + info.Object[:2] + "/" + info.Object[2:]; len(keys) != 1 || keys[0] != want {
		t.Fatalf("keys %v, want [%s]", keys, want)
	}
	if left, _ := os.ReadDir(spool); len(left) != 0 {
		t.Fatalf("spool not empty: %v", left)
	}
}

// Endpoint reports what the SDK resolved, here a config file's
// endpoint_url with no AWS_ENDPOINT_URL set, which qt serve logs.
func TestS3EndpointFromConfigFile(t *testing.T) {
	base := s3TestConfig(t)
	bucket := newTestBucket(t, base)
	ep := aws.ToString(base.BaseEndpoint)
	for _, k := range []string{"AWS_ENDPOINT_URL", "AWS_ENDPOINT_URL_S3", "AWS_PROFILE", "AWS_IGNORE_CONFIGURED_ENDPOINT_URLS"} {
		t.Setenv(k, "")
	}
	dir := t.TempDir()
	file, empty := filepath.Join(dir, "config"), filepath.Join(dir, "credentials")
	os.WriteFile(file, []byte("[default]\nendpoint_url = "+ep+"\n"), 0o600)
	os.WriteFile(empty, nil, 0o600)
	ctx := context.Background()
	cfg, err := config.LoadDefaultConfig(ctx, config.WithSharedConfigFiles([]string{file}),
		config.WithSharedCredentialsFiles([]string{empty}), config.WithRegion(base.Region),
		config.WithCredentialsProvider(base.Credentials))
	if err != nil {
		t.Fatal(err)
	}
	s, err := newS3(ctx, cfg, S3Config{Bucket: bucket, PathStyle: true, SpoolDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Endpoint(); got != ep {
		t.Fatalf("endpoint %q, want %q", got, ep)
	}
}

// Connecting leaves the spool alone (a server waiting to take over must
// not delete the running one's uploads); OpenSpool clears a crashed Put's
// file. Connecting refuses a bucket that isn't there.
func TestS3Open(t *testing.T) {
	cfg := s3TestConfig(t)
	bucket := newTestBucket(t, cfg)
	spool := t.TempDir()
	os.WriteFile(filepath.Join(spool, ".tmp-123"), []byte("torn"), 0o600)
	s, err := newS3(context.Background(), cfg, S3Config{Bucket: bucket, PathStyle: true, SpoolDir: spool})
	if err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(spool); len(left) != 1 {
		t.Fatalf("connecting touched the spool: %v", left)
	}
	if err := s.OpenSpool(); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(spool); len(left) != 0 {
		t.Fatalf("spool leftovers kept: %v", left)
	}
	if _, err := newS3(context.Background(), cfg, S3Config{Bucket: bucket + "-missing", PathStyle: true, SpoolDir: spool}); err == nil {
		t.Fatal("opened a missing bucket")
	}
}
