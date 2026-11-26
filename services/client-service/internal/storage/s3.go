package storage

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

// S3Config configures the S3-compatible adapter. It is supplied from
// CLIENT_S3_* environment variables; nothing here has a filesystem fallback.
type S3Config struct {
	Endpoint     string
	Region       string
	Bucket       string
	AccessKey    string
	SecretKey    string
	UsePathStyle bool
	// ChecksumMode is "sha256" (default), "md5" or "off". Some third-party
	// S3 implementations reject x-amz-checksum-sha256 or the SDK's default
	// CRC32, so the mode is configurable.
	ChecksumMode string
	Timeout      time.Duration
	MaxAttempts  int
}

// S3Store stores documents in a private S3-compatible bucket.
type S3Store struct {
	client       *s3.Client
	bucket       string
	checksumMode string
}

// NewS3 builds the adapter. It does not contact the storage: an unavailable
// bucket must surface as 503 on operations instead of preventing startup.
func NewS3(ctx context.Context, cfg S3Config) (*S3Store, error) {
	if strings.TrimSpace(cfg.Endpoint) == "" || strings.TrimSpace(cfg.Bucket) == "" {
		return nil, errors.New("s3 endpoint and bucket are required")
	}
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	if cfg.ChecksumMode == "" {
		cfg.ChecksumMode = "sha256"
	}
	switch cfg.ChecksumMode {
	case "sha256", "md5", "off":
	default:
		return nil, fmt.Errorf("unsupported s3 checksum mode %q", cfg.ChecksumMode)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 3
	}

	loadOptions := []func(*config.LoadOptions) error{
		config.WithRegion(cfg.Region),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(cfg.AccessKey, cfg.SecretKey, "")),
		config.WithRetryMaxAttempts(cfg.MaxAttempts),
		// Since 2025 the SDK adds CRC32 by default; third-party S3 servers
		// may reject it, so only send a checksum when we ask for one.
		config.WithRequestChecksumCalculation(aws.RequestChecksumCalculationWhenRequired),
		config.WithResponseChecksumValidation(aws.ResponseChecksumValidationWhenRequired),
		config.WithHTTPClient(&http.Client{Timeout: cfg.Timeout}),
	}
	awsConfig, err := config.LoadDefaultConfig(ctx, loadOptions...)
	if err != nil {
		return nil, fmt.Errorf("load aws config: %w", err)
	}
	client := s3.NewFromConfig(awsConfig, func(options *s3.Options) {
		options.BaseEndpoint = aws.String(cfg.Endpoint)
		options.UsePathStyle = cfg.UsePathStyle
	})
	return &S3Store{client: client, bucket: cfg.Bucket, checksumMode: cfg.ChecksumMode}, nil
}

// Put uploads a bounded object with a single PUT. The body is in memory, so
// the request is seekable and safe to retry.
func (s *S3Store) Put(ctx context.Context, object Object) error {
	if object.Bucket == "" {
		object.Bucket = s.bucket
	}
	if object.Size() > 5<<20 {
		return fmt.Errorf("%w: object is too large", ErrRejected)
	}
	input := &s3.PutObjectInput{
		Bucket:        aws.String(object.Bucket),
		Key:           aws.String(object.Key),
		Body:          bytes.NewReader(object.Content),
		ContentLength: aws.Int64(int64(len(object.Content))),
		ContentType:   aws.String(object.ContentType),
	}
	switch s.checksumMode {
	case "sha256":
		digest, err := hex.DecodeString(object.SHA256Hex)
		if err != nil || len(digest) != sha256.Size {
			return fmt.Errorf("%w: invalid sha256 %q", ErrRejected, object.SHA256Hex)
		}
		input.ChecksumSHA256 = aws.String(base64.StdEncoding.EncodeToString(digest))
	case "md5":
		sum := md5.Sum(object.Content)
		input.ContentMD5 = aws.String(base64.StdEncoding.EncodeToString(sum[:]))
	}
	if _, err := s.client.PutObject(ctx, input); err != nil {
		return mapError(err)
	}
	return nil
}

// Open returns the object body. The caller must close it.
func (s *S3Store) Open(ctx context.Context, ref Ref) (io.ReadCloser, Info, error) {
	if ref.Bucket == "" {
		ref.Bucket = s.bucket
	}
	output, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(ref.Bucket),
		Key:    aws.String(ref.Key),
	})
	if err != nil {
		return nil, Info{}, mapError(err)
	}
	var size int64
	if output.ContentLength != nil {
		size = *output.ContentLength
	}
	var contentType string
	if output.ContentType != nil {
		contentType = *output.ContentType
	}
	return output.Body, Info{Size: size, ContentType: contentType}, nil
}

// Stat returns object metadata without reading the body.
func (s *S3Store) Stat(ctx context.Context, ref Ref) (Info, error) {
	if ref.Bucket == "" {
		ref.Bucket = s.bucket
	}
	output, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(ref.Bucket),
		Key:    aws.String(ref.Key),
	})
	if err != nil {
		return Info{}, mapError(err)
	}
	var size int64
	if output.ContentLength != nil {
		size = *output.ContentLength
	}
	var contentType string
	if output.ContentType != nil {
		contentType = *output.ContentType
	}
	return Info{Size: size, ContentType: contentType}, nil
}

// Delete removes the object. Deleting a missing object is not an error:
// the deletion worker retries jobs and must stay idempotent.
func (s *S3Store) Delete(ctx context.Context, ref Ref) error {
	if ref.Bucket == "" {
		ref.Bucket = s.bucket
	}
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(ref.Bucket),
		Key:    aws.String(ref.Key),
	})
	if err != nil {
		mapped := mapError(err)
		if errors.Is(mapped, ErrNotFound) {
			return nil
		}
		return mapped
	}
	return nil
}

// List enumerates every object under prefix (paginated).
func (s *S3Store) List(ctx context.Context, bucket, prefix string) ([]ListedObject, error) {
	if bucket == "" {
		bucket = s.bucket
	}
	var items []ListedObject
	paginator := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{
		Bucket: aws.String(bucket),
		Prefix: aws.String(prefix),
	})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return nil, mapError(err)
		}
		for _, item := range page.Contents {
			var size int64
			if item.Size != nil {
				size = *item.Size
			}
			items = append(items, ListedObject{Ref: Ref{Bucket: bucket, Key: aws.ToString(item.Key)}, Size: size})
		}
	}
	return items, nil
}

// Healthy reports whether the bucket is reachable. It is used by diagnostics,
// not by the readiness endpoint: a storage outage must yield 503 on document
// operations rather than a restart loop.
func (s *S3Store) Healthy(ctx context.Context) error {
	_, err := s.client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(s.bucket)})
	if err != nil {
		return mapError(err)
	}
	return nil
}

// errNotFoundCodes lists S3 error codes that mean "no such object".
var errNotFoundCodes = map[string]bool{
	"NoSuchKey": true, "NotFound": true, "NoSuchBucket": true,
}

// errRejectedCodes lists S3 error codes that must not be retried.
var errRejectedCodes = map[string]bool{
	"AccessDenied": true, "InvalidAccessKeyId": true, "SignatureDoesNotMatch": true,
	"BadDigest": true, "InvalidRequest": true, "NotImplemented": true,
	"EntityTooLarge": true, "InvalidArgument": true,
}

func mapError(err error) error {
	if err == nil {
		return nil
	}
	var api smithy.APIError
	if errors.As(err, &api) {
		if errNotFoundCodes[api.ErrorCode()] {
			return fmt.Errorf("%w: %v", ErrNotFound, err)
		}
		if errRejectedCodes[api.ErrorCode()] {
			return fmt.Errorf("%w: %v", ErrRejected, err)
		}
	}
	var responseError *awshttp.ResponseError
	if errors.As(err, &responseError) {
		switch status := responseError.HTTPStatusCode(); {
		case status == http.StatusNotFound:
			return fmt.Errorf("%w: %v", ErrNotFound, err)
		case status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500:
			return fmt.Errorf("%w: %v", ErrUnavailable, err)
		case status >= 400:
			return fmt.Errorf("%w: %v", ErrRejected, err)
		}
	}
	return fmt.Errorf("%w: %v", ErrUnavailable, err)
}

// Size reports the object length.
func (o Object) Size() int64 { return int64(len(o.Content)) }
