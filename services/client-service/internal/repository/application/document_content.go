package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
)

// GetDocumentContent streams the original from object storage. Authorization
// and ownership are checked by the query before anything is read from S3.
func (r *Repository) GetDocumentContent(ctx context.Context, params model.GetDocumentContentParams) (model.DocumentContent, error) {
	var document model.DocumentContent
	var bucket, objectKey *string
	var sizeBytes int64
	var orgID uuid.UUID
	var digest string
	err := r.db.QueryRow(ctx, `
		SELECT d.file_name, d.bucket, d.storage_key, d.size_bytes, a.org_id, d.sha256
		FROM application_documents d
		JOIN applications a ON a.id = d.application_id
		WHERE d.id = $2 AND d.application_id = $1
		  AND a.submitted_at IS NOT NULL AND a.status <> 'DRAFT' AND d.upload_state = 'CONFIRMED'`,
		params.ApplicationID, params.DocumentID).Scan(&document.FileName, &bucket, &objectKey, &sizeBytes, &orgID, &digest)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.DocumentContent{}, domain.ErrDocumentNotFound
	}
	if err != nil {
		return model.DocumentContent{}, fmt.Errorf("fetch document content metadata: %w", err)
	}
	// Rows uploaded before the S3 migration have no bucket. They must be
	// migrated first; silently reading the old volume is forbidden.
	if bucket == nil || objectKey == nil || *objectKey != documentObjectKey(orgID, params.ApplicationID, params.DocumentID) || *bucket != r.bucket {
		return model.DocumentContent{}, domain.ErrDocumentNotFound
	}
	body, info, err := r.store.Open(ctx, storage.Ref{Bucket: *bucket, Key: *objectKey})
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return model.DocumentContent{}, domain.ErrDocumentNotFound
		}
		return model.DocumentContent{}, mapStorageError("read document", err)
	}
	defer func() { _ = body.Close() }()
	if info.Size != sizeBytes {
		return model.DocumentContent{}, fmt.Errorf("document object size %d does not match metadata %d", info.Size, sizeBytes)
	}
	document.Content, err = io.ReadAll(io.LimitReader(body, sizeBytes+1))
	if err != nil {
		return model.DocumentContent{}, fmt.Errorf("%w: read document content: %v", domain.ErrStorageUnavailable, err)
	}
	if int64(len(document.Content)) != sizeBytes {
		return model.DocumentContent{}, errors.New("document content size does not match metadata")
	}
	sum := sha256.Sum256(document.Content)
	if hex.EncodeToString(sum[:]) != digest {
		return model.DocumentContent{}, errors.New("document SHA-256 does not match metadata")
	}
	return document, nil
}
