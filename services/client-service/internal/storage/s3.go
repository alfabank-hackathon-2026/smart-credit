package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

var ErrUnavailable = errors.New("document storage unavailable")

type Store interface {
	Bucket() string
	Put(context.Context, string, io.Reader, int64, string) error
	Get(context.Context, string, string) (io.ReadCloser, error)
	Delete(context.Context, string, string) error
}

type S3 struct {
	client *minio.Client
	bucket string
}

type Config struct {
	Endpoint  string `env:"CLIENT_S3_ENDPOINT" env-default:"http://127.0.0.1:9000"`
	Bucket    string `env:"CLIENT_S3_BUCKET" env-default:"client-documents"`
	Region    string `env:"CLIENT_S3_REGION" env-default:"us-east-1"`
	AccessKey string `env:"CLIENT_S3_ACCESS_KEY"`
	SecretKey string `env:"CLIENT_S3_SECRET_KEY"`
}

func New(cfg Config) (*S3, error) {
	endpoint, err := url.Parse(cfg.Endpoint)
	if err != nil || endpoint.Host == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || (endpoint.Path != "" && endpoint.Path != "/") || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || strings.TrimSpace(cfg.Bucket) == "" {
		return nil, errors.New("invalid CLIENT_S3_ENDPOINT or CLIENT_S3_BUCKET")
	}
	client, err := minio.New(endpoint.Host, &minio.Options{Creds: credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""), Secure: endpoint.Scheme == "https", Region: cfg.Region, BucketLookup: minio.BucketLookupPath})
	if err != nil {
		return nil, fmt.Errorf("create S3 client: %w", err)
	}
	return &S3{client: client, bucket: cfg.Bucket}, nil
}

func (s *S3) Bucket() string { return s.bucket }
func (s *S3) Put(ctx context.Context, key string, content io.Reader, size int64, contentType string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := s.client.PutObject(ctx, s.bucket, key, content, size, minio.PutObjectOptions{ContentType: contentType, DisableMultipart: true})
	return unavailable(err)
}

func (s *S3) Get(ctx context.Context, bucket, key string) (io.ReadCloser, error) {
	if bucket != s.bucket || key == "" {
		return nil, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	object, err := s.client.GetObject(ctx, bucket, key, minio.GetObjectOptions{})
	if err != nil {
		cancel()
		return nil, unavailable(err)
	}
	if _, err := object.Stat(); err != nil {
		_ = object.Close()
		cancel()
		return nil, unavailable(err)
	}
	return &timedReader{ReadCloser: object, cancel: cancel}, nil
}

func (s *S3) Delete(ctx context.Context, bucket, key string) error {
	if bucket != s.bucket || key == "" {
		return ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return unavailable(s.client.RemoveObject(ctx, bucket, key, minio.RemoveObjectOptions{}))
}

func unavailable(err error) error {
	if err == nil {
		return nil
	}
	// Do not expose signed URLs or credentials in errors that can be logged.
	return ErrUnavailable
}

// EnsurePrivate is an explicit provisioning operation, never an upload fallback.
func (s *S3) EnsurePrivate(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	exists, err := s.client.BucketExists(ctx, s.bucket)
	if err != nil {
		return unavailable(err)
	}
	if !exists {
		if err := s.client.MakeBucket(ctx, s.bucket, minio.MakeBucketOptions{}); err != nil && minio.ToErrorResponse(err).Code != "BucketAlreadyOwnedByYou" {
			return unavailable(err)
		}
	}
	policy, err := s.client.GetBucketPolicy(ctx, s.bucket)
	if err != nil {
		return unavailable(err)
	}
	if strings.TrimSpace(policy) != "" {
		return errors.New("document bucket must not have a public policy")
	}
	return nil
}

type timedReader struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (r *timedReader) Close() error { defer r.cancel(); return r.ReadCloser.Close() }
