package documentmigration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
)

// One verifies an original, uploads it, verifies downloaded bytes, then changes
// database addressing atomically. Source files and the volume are never removed.
func One(ctx context.Context, db *pgxpool.Pool, store storage.Store, directory string) (bool, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var key, expectedHash string
	var application uuid.UUID
	var size int64
	err = tx.QueryRow(ctx, `SELECT object_key,application_id,size_bytes,sha256 FROM document_objects WHERE bucket='' AND deleted_at IS NULL ORDER BY created_at,object_key FOR UPDATE SKIP LOCKED LIMIT 1`).Scan(&key, &application, &size, &expectedHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if size <= 0 || size > 5*1024*1024 {
		return false, errors.New("legacy document size is outside limits")
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return false, err
	}
	defer root.Close()
	// Legacy keys were generated as application UUID/document UUID. Reject any
	// changed key before opening it, even though OpenRoot also confines traversal.
	if len(key) != 73 || key[:36] != application.String() || key[36] != '/' {
		return false, errors.New("invalid legacy object key")
	}
	if _, err := uuid.Parse(key[37:]); err != nil {
		return false, errors.New("invalid legacy document ID")
	}
	info, err := root.Lstat(key)
	if err != nil || !info.Mode().IsRegular() {
		return false, errors.New("legacy document must be a regular file")
	}
	file, err := root.Open(key)
	if err != nil {
		return false, err
	}
	content, err := io.ReadAll(io.LimitReader(file, size+1))
	_ = file.Close()
	hash := sha256.Sum256(content)
	if err != nil || int64(len(content)) != size || hex.EncodeToString(hash[:]) != expectedHash {
		return false, errors.New("legacy document checksum or size mismatch")
	}
	target := "documents/" + uuid.NewString()
	bucket := store.Bucket()
	if _, err := db.Exec(ctx, `INSERT INTO document_objects(bucket,object_key,application_id,size_bytes,sha256,content_type) VALUES($1,$2,$3,$4,$5,'application/octet-stream')`, bucket, target, application, size, expectedHash); err != nil {
		return false, err
	}
	var locked string
	if err := tx.QueryRow(ctx, `SELECT object_key FROM document_objects WHERE bucket=$1 AND object_key=$2 FOR UPDATE`, bucket, target).Scan(&locked); err != nil {
		return false, err
	}
	commitAttempted := false
	defer func() {
		if !commitAttempted {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			_ = store.Delete(cleanup, bucket, target)
		}
	}()
	if err := store.Put(ctx, target, bytes.NewReader(content), size, "application/octet-stream"); err != nil {
		return false, err
	}
	remote, err := store.Get(ctx, bucket, target)
	if err != nil {
		return false, err
	}
	verified, err := io.ReadAll(io.LimitReader(remote, size+1))
	_ = remote.Close()
	if err != nil || !bytes.Equal(verified, content) {
		return false, errors.New("S3 document verification failed")
	}
	if _, err := tx.Exec(ctx, `UPDATE application_documents SET storage_bucket=$1,storage_key=$2 WHERE storage_bucket='' AND storage_key=$3`, bucket, target, key); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE document_objects SET delete_requested_at=(SELECT delete_requested_at FROM document_objects WHERE bucket='' AND object_key=$3) WHERE bucket=$1 AND object_key=$2`, bucket, target, key); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM document_objects WHERE bucket='' AND object_key=$1`, key); err != nil {
		return false, err
	}
	commitAttempted = true
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit verified document migration: %w", err)
	}
	return true, nil
}
