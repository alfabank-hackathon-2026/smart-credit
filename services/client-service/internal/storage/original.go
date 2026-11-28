package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
)

var ErrIntegrity = errors.New("document original does not match stored metadata")

const MaxOriginalSize = 5 * 1024 * 1024

// ReadOriginal enforces the upload limit and verifies the byte length and hash before use.
func ReadOriginal(ctx context.Context, store Store, bucket, key, expectedHash string, size int64) ([]byte, error) {
	if store == nil || bucket == "" {
		return nil, ErrUnavailable
	}
	if size <= 0 || size > MaxOriginalSize {
		return nil, ErrIntegrity
	}
	reader, err := store.Get(ctx, bucket, key)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer func() { _ = reader.Close() }()
	b, err := io.ReadAll(io.LimitReader(reader, size+1))
	if err != nil {
		return nil, ErrUnavailable
	}
	sum := sha256.Sum256(b)
	if int64(len(b)) != size || hex.EncodeToString(sum[:]) != expectedHash {
		return nil, ErrIntegrity
	}
	return b, nil
}
