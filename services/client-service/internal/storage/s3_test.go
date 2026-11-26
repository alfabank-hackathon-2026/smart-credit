package storage

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/aws/smithy-go"
)

type apiError struct {
	code string
}

func (e apiError) Error() string                 { return e.code }
func (e apiError) ErrorCode() string             { return e.code }
func (e apiError) ErrorMessage() string          { return e.code }
func (e apiError) ErrorFault() smithy.ErrorFault { return smithy.FaultClient }

func TestMapError(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		target error
	}{
		{"no such key", apiError{code: "NoSuchKey"}, ErrNotFound},
		{"no such bucket", apiError{code: "NoSuchBucket"}, ErrNotFound},
		{"access denied", apiError{code: "AccessDenied"}, ErrRejected},
		{"bad digest", apiError{code: "BadDigest"}, ErrRejected},
		{"unknown api error", apiError{code: "SlowDown"}, ErrUnavailable},
		{"network", errors.New("dial tcp: connection refused"), ErrUnavailable},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			mapped := mapError(test.err)
			if !errors.Is(mapped, test.target) {
				t.Fatalf("mapError(%v) = %v, want %v", test.err, mapped, test.target)
			}
		})
	}
	if mapError(nil) != nil {
		t.Fatal("nil must stay nil")
	}
}

func TestChecksumEncodingsDiffer(t *testing.T) {
	content := []byte("statement")
	sum := sha256.Sum256(content)
	hexDigest := hex.EncodeToString(sum[:])
	header := base64.StdEncoding.EncodeToString(sum[:])
	if header == hexDigest {
		t.Fatal("the checksum header must be base64, not hex")
	}
	decoded, err := hex.DecodeString(hexDigest)
	if err != nil || len(decoded) != sha256.Size {
		t.Fatalf("hex digest must decode to 32 bytes: %v", err)
	}
	if base64.StdEncoding.EncodeToString(decoded) != header {
		t.Fatal("checksum header must be base64 of the raw digest")
	}
	md5sum := md5.Sum(content)
	if base64.StdEncoding.EncodeToString(md5sum[:]) == "" {
		t.Fatal("md5 fallback must produce a value")
	}
}

func TestNewS3ValidatesConfig(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := NewS3(ctx, S3Config{Bucket: "b"}); err == nil {
		t.Fatal("endpoint must be required")
	}
	if _, err := NewS3(ctx, S3Config{Endpoint: "http://127.0.0.1:9000", Bucket: "b", ChecksumMode: "crc"}); err == nil {
		t.Fatal("unknown checksum mode must be rejected")
	}
}
