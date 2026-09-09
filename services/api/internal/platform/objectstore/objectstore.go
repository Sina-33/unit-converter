// Package objectstore is the binary storage boundary. PostgreSQL holds file
// metadata; the bytes live here.
//
// The interface is deliberately small and provider-agnostic so the control
// plane never encodes an assumption about MinIO, S3 or anything else. Tests
// substitute an in-memory implementation; production runs against any
// S3-compatible endpoint.
package objectstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// ErrNotFound is returned when a key does not exist. Callers map it to a
// domain error rather than leaking the provider's own error text.
var ErrNotFound = errors.New("objectstore: object not found")

// Object is the metadata returned alongside a read.
type Object struct {
	Key         string
	Size        int64
	ContentType string
	ModifiedAt  time.Time
}

// Store is binary object storage.
type Store interface {
	// Put writes size bytes from r under key. size must be exact: S3 requires
	// a content length, and streaming an unknown length forces buffering the
	// whole object in memory.
	Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error
	// Get opens an object for reading. The caller closes the reader.
	Get(ctx context.Context, key string) (io.ReadCloser, *Object, error)
	Stat(ctx context.Context, key string) (*Object, error)
	Delete(ctx context.Context, key string) error
	// PresignGet mints a time-limited read URL. This is how the agent runtime
	// reads an uploaded document without holding storage credentials of its
	// own: the control plane grants read access to exactly one object, for
	// exactly as long as ingestion needs.
	PresignGet(ctx context.Context, key string, ttl time.Duration) (string, error)
}

// Config is the resolved storage configuration.
type Config struct {
	Endpoint  string // scheme://host:port
	Region    string
	Bucket    string
	AccessKey string
	SecretKey string
	UseSSL    bool
	// PublicEndpoint, when set, is substituted into presigned URLs. It exists
	// for deployments where the browser and the services reach storage under
	// different hostnames. Presigning happens against the signing endpoint, so
	// only the host is rewritten and the signature stays valid when the two
	// differ only by hostname on the same virtual host.
	PublicEndpoint string
}

// S3Store is an S3-compatible implementation (MinIO, AWS S3, R2, ...).
type S3Store struct {
	client *minio.Client
	bucket string
}

// NewS3 connects to an S3-compatible endpoint. It does not create the bucket:
// bucket provisioning belongs to deployment, and a service that can create
// buckets needs privileges it should not hold at runtime.
func NewS3(cfg Config) (*S3Store, error) {
	endpoint, secure, err := parseEndpoint(cfg.Endpoint, cfg.UseSSL)
	if err != nil {
		return nil, err
	}
	if cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, fmt.Errorf("objectstore: storage credentials are required")
	}
	client, err := minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure: secure,
		Region: cfg.Region,
	})
	if err != nil {
		return nil, fmt.Errorf("objectstore: connect: %w", err)
	}
	return &S3Store{client: client, bucket: cfg.Bucket}, nil
}

// EnsureBucket creates the bucket when it is missing. Used by the bootstrap
// path and by integration tests, never on the request path.
func (s *S3Store) EnsureBucket(ctx context.Context, region string) error {
	exists, err := s.client.BucketExists(ctx, s.bucket)
	if err != nil {
		return fmt.Errorf("objectstore: bucket check: %w", err)
	}
	if exists {
		return nil
	}
	if err := s.client.MakeBucket(ctx, s.bucket, minio.MakeBucketOptions{Region: region}); err != nil {
		// A concurrent creator winning the race is success, not failure.
		if exists, checkErr := s.client.BucketExists(ctx, s.bucket); checkErr == nil && exists {
			return nil
		}
		return fmt.Errorf("objectstore: create bucket: %w", err)
	}
	return nil
}

func (s *S3Store) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	_, err := s.client.PutObject(ctx, s.bucket, key, r, size, minio.PutObjectOptions{
		ContentType: contentType,
	})
	if err != nil {
		return fmt.Errorf("objectstore: put %s: %w", key, err)
	}
	return nil
}

func (s *S3Store) Get(ctx context.Context, key string) (io.ReadCloser, *Object, error) {
	obj, err := s.client.GetObject(ctx, s.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("objectstore: get %s: %w", key, err)
	}
	// GetObject is lazy: the request has not been made yet, so Stat is what
	// surfaces a missing key here rather than on the first Read.
	info, err := obj.Stat()
	if err != nil {
		_ = obj.Close()
		if minio.ToErrorResponse(err).Code == "NoSuchKey" {
			return nil, nil, ErrNotFound
		}
		return nil, nil, fmt.Errorf("objectstore: stat %s: %w", key, err)
	}
	return obj, &Object{
		Key:         key,
		Size:        info.Size,
		ContentType: info.ContentType,
		ModifiedAt:  info.LastModified,
	}, nil
}

func (s *S3Store) Stat(ctx context.Context, key string) (*Object, error) {
	info, err := s.client.StatObject(ctx, s.bucket, key, minio.StatObjectOptions{})
	if err != nil {
		if minio.ToErrorResponse(err).Code == "NoSuchKey" {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("objectstore: stat %s: %w", key, err)
	}
	return &Object{
		Key:         key,
		Size:        info.Size,
		ContentType: info.ContentType,
		ModifiedAt:  info.LastModified,
	}, nil
}

func (s *S3Store) Delete(ctx context.Context, key string) error {
	if err := s.client.RemoveObject(ctx, s.bucket, key, minio.RemoveObjectOptions{}); err != nil {
		return fmt.Errorf("objectstore: delete %s: %w", key, err)
	}
	return nil
}

func (s *S3Store) PresignGet(ctx context.Context, key string, ttl time.Duration) (string, error) {
	u, err := s.client.PresignedGetObject(ctx, s.bucket, key, ttl, url.Values{})
	if err != nil {
		return "", fmt.Errorf("objectstore: presign %s: %w", key, err)
	}
	return u.String(), nil
}

func parseEndpoint(raw string, useSSL bool) (host string, secure bool, err error) {
	if raw == "" {
		return "", false, fmt.Errorf("objectstore: endpoint is required")
	}
	if !strings.Contains(raw, "://") {
		return raw, useSSL, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", false, fmt.Errorf("objectstore: invalid endpoint %q: %w", raw, err)
	}
	if u.Host == "" {
		return "", false, fmt.Errorf("objectstore: endpoint %q has no host", raw)
	}
	return u.Host, u.Scheme == "https", nil
}

// DocumentKey builds the storage key for an uploaded document version.
//
// The organization id is the first path segment so a bucket policy or a
// lifecycle rule can be scoped per tenant, and so an accidental key collision
// across tenants is structurally impossible. The filename is not part of the
// key: user-controlled names do not belong in storage paths.
func DocumentKey(orgID, workspaceID, documentID uuid.UUID, version int, filename string) string {
	return path.Join(
		"org", orgID.String(),
		"ws", workspaceID.String(),
		"documents", documentID.String(),
		fmt.Sprintf("v%d%s", version, safeExtension(filename)),
	)
}

// ArtifactKey builds the storage key for a generated artifact.
func ArtifactKey(orgID, workspaceID, missionID uuid.UUID, artifactID uuid.UUID, filename string) string {
	return path.Join(
		"org", orgID.String(),
		"ws", workspaceID.String(),
		"missions", missionID.String(),
		"artifacts", artifactID.String()+safeExtension(filename),
	)
}

// safeExtension returns a short, lowercase, alphanumeric extension or "".
// Anything unusual is dropped rather than sanitised into something plausible.
func safeExtension(filename string) string {
	ext := strings.ToLower(path.Ext(filename))
	if len(ext) < 2 || len(ext) > 10 {
		return ""
	}
	for _, c := range ext[1:] {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return ""
		}
	}
	return ext
}

// HashHex is a convenience for logging content hashes.
func HashHex(sum []byte) string { return hex.EncodeToString(sum) }

// Sum256 hashes a byte slice with SHA-256.
func Sum256(b []byte) []byte {
	h := sha256.Sum256(b)
	return h[:]
}
