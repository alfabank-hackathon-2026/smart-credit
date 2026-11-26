// Package storage is the client-service adapter for document originals.
// The runtime implementation is S3-compatible object storage; there is no
// local filesystem fallback (TZ_Pravki.md §8).
package storage

import (
	"context"
	"errors"
	"io"
)

// Ref is an immutable address of one object.
type Ref struct {
	Bucket string
	Key    string
}

// Object is a bounded document body ready to be stored.
type Object struct {
	Ref
	Content     []byte
	ContentType string
	// SHA256Hex is the lowercase hex digest of Content. It is sent to the
	// object storage as a checksum when the backend supports it.
	SHA256Hex string
}

// Info describes a stored object.
type Info struct {
	Size        int64
	ContentType string
}

// Store keeps document originals. Implementations must not write to the
// local filesystem.
type Store interface {
	Put(ctx context.Context, object Object) error
	Open(ctx context.Context, ref Ref) (io.ReadCloser, Info, error)
	Stat(ctx context.Context, ref Ref) (Info, error)
	Delete(ctx context.Context, ref Ref) error
}

// ListedObject is a bucket entry returned by Lister.
type ListedObject struct {
	Ref
	Size int64
}

// Lister is implemented by stores that can enumerate a key prefix. It is used
// only by the orphan reconciler, not on the request path.
type Lister interface {
	List(ctx context.Context, bucket, prefix string) ([]ListedObject, error)
}

var (
	// ErrUnavailable means the storage cannot be reached or timed out.
	ErrUnavailable = errors.New("storage unavailable")
	// ErrNotFound means the object does not exist.
	ErrNotFound = errors.New("storage object not found")
	// ErrRejected means the storage refused the request (bad credentials,
	// unsupported checksum, policy denial). Retrying will not help.
	ErrRejected = errors.New("storage rejected object")
)
