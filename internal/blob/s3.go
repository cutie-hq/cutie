package blob

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

// S3 is the Store on an S3-compatible bucket, keyed like FS:
// <ws>/<sum[:2]>/<sum[2:]>.
//
// The sha256 isn't known until the body has streamed, so a Put spools to a
// temp file in a local directory while hashing, then uploads it with one
// PutObject carrying the sha256 checksum (S3 verifies the bytes). PutObject
// is atomic, so a failed or cancelled Put leaves nothing visible; content
// the bucket already holds is not uploaded again. Get's body is a network
// stream, not an io.Seeker.
type S3 struct {
	c      *s3.Client
	bucket string
	spool  string
}

var _ Store = (*S3)(nil)

// S3Config configures the S3 Store. Credentials, region and endpoint
// (AWS_ENDPOINT_URL) come from the SDK's usual sources.
type S3Config struct {
	Bucket string
	// PathStyle addresses the bucket as <endpoint>/<bucket>, which most
	// S3-compatible servers need, instead of <bucket>.<endpoint>.
	PathStyle bool
	// SpoolDir holds Puts in flight. OpenSpool creates it and removes a
	// crash's leftovers.
	SpoolDir string
}

// NewS3 connects to the store, loading the AWS config the SDK way, and
// checks that the bucket is reachable so a wrong bucket, endpoint or
// credential fails at startup. It touches no local files: call OpenSpool
// before the first Put.
func NewS3(ctx context.Context, c S3Config) (*S3, error) {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("s3 blob store: %w", err)
	}
	return newS3(ctx, cfg, c)
}

func newS3(ctx context.Context, cfg aws.Config, c S3Config) (*S3, error) {
	if c.Bucket == "" {
		return nil, errors.New("s3 blob store: no bucket")
	}
	if cfg.Region == "" {
		// The SDK resolves none when only an endpoint is configured, and
		// every request would then fail with an obscure signing error.
		return nil, errors.New("S3 blob store needs a region: set AWS_REGION (S3-compatible servers usually accept any, e.g. us-east-1)")
	}
	s := &S3{
		c:      s3.NewFromConfig(cfg, func(o *s3.Options) { o.UsePathStyle = c.PathStyle }),
		bucket: c.Bucket,
		spool:  c.SpoolDir,
	}
	if _, err := s.c.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: &s.bucket}); err != nil {
		return nil, fmt.Errorf("s3 blob store: bucket %q: %w", s.bucket, err)
	}
	return s, nil
}

// OpenSpool creates the spool directory and removes the files a crashed
// Put left there. Call it once nothing else can be using the directory:
// qt serve does so after it takes the data directory's writer lock, so a
// server waiting to take over never deletes the running one's uploads.
func (s *S3) OpenSpool() error {
	if err := os.MkdirAll(s.spool, 0o750); err != nil {
		return err
	}
	leftovers, _ := filepath.Glob(filepath.Join(s.spool, ".tmp-*"))
	for _, p := range leftovers {
		os.Remove(p)
	}
	return nil
}

// Endpoint is the endpoint the client resolved (AWS_ENDPOINT_URL_S3,
// AWS_ENDPOINT_URL or a config file's endpoint_url), or "" for AWS's own.
func (s *S3) Endpoint() string { return aws.ToString(s.c.Options().BaseEndpoint) }

func key(ws, sum string) (string, error) {
	if err := checkWS(ws); err != nil {
		return "", err
	}
	if err := checkSum(sum); err != nil {
		return "", err
	}
	return ws + "/" + sum[:2] + "/" + sum[2:], nil
}

func (s *S3) Put(ctx context.Context, ws string, r io.Reader) (Info, error) {
	if err := checkWS(ws); err != nil {
		return Info{}, err
	}
	f, err := os.CreateTemp(s.spool, ".tmp-*")
	if err != nil {
		return Info{}, err
	}
	defer func() {
		f.Close()
		os.Remove(f.Name())
	}()

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), ctxReader{ctx, r})
	if err != nil {
		return Info{}, err
	}
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	sum := h.Sum(nil)
	info := Info{SHA256: hex.EncodeToString(sum), Size: n}
	k, _ := key(ws, info.SHA256)
	if ok, err := s.head(ctx, k); err != nil || ok {
		return info, err // ok: already stored, dedupe
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return Info{}, err
	}
	_, err = s.c.PutObject(ctx, &s3.PutObjectInput{
		Bucket:         &s.bucket,
		Key:            &k,
		Body:           f,
		ContentLength:  &n,
		ChecksumSHA256: aws.String(base64.StdEncoding.EncodeToString(sum)),
	})
	if err != nil {
		return Info{}, err
	}
	return info, nil
}

func (s *S3) Get(ctx context.Context, ws, sum string) (io.ReadCloser, Info, error) {
	k, err := key(ws, sum)
	if err != nil {
		return nil, Info{}, err
	}
	out, err := s.c.GetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: &k})
	if isNotFound(err) {
		return nil, Info{}, ErrNotFound
	}
	if err != nil {
		return nil, Info{}, err
	}
	return out.Body, Info{SHA256: sum, Size: aws.ToInt64(out.ContentLength)}, nil
}

func (s *S3) Delete(ctx context.Context, ws, sum string) error {
	k, err := key(ws, sum)
	if err != nil {
		return err
	}
	// S3 deletes of an absent key succeed.
	_, err = s.c.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &s.bucket, Key: &k})
	if isNotFound(err) {
		return nil
	}
	return err
}

func (s *S3) Exists(ctx context.Context, ws, sum string) (bool, error) {
	k, err := key(ws, sum)
	if err != nil {
		return false, err
	}
	return s.head(ctx, k)
}

func (s *S3) head(ctx context.Context, k string) (bool, error) {
	_, err := s.c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &s.bucket, Key: &k})
	if isNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// isNotFound reports an absent key: GetObject says NoSuchKey, HeadObject
// (no response body) says NotFound.
func isNotFound(err error) bool {
	var ae smithy.APIError
	if !errors.As(err, &ae) {
		return false
	}
	switch ae.ErrorCode() {
	case "NoSuchKey", "NotFound":
		return true
	}
	return false
}
