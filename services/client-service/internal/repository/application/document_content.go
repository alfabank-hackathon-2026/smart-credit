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

func (r *Repository) GetDocumentContent(ctx context.Context, params model.GetDocumentContentParams) (model.DocumentContent, error) {
	var document model.DocumentContent
	var bucket, key, expectedHash string
	var size int64
	err := r.db.QueryRow(ctx, `SELECT d.file_name,d.storage_bucket,d.storage_key,d.size_bytes,d.sha256
 FROM application_documents d JOIN applications a ON a.id=d.application_id
 WHERE d.id=$2 AND d.application_id=$1 AND (($3::uuid<>'00000000-0000-0000-0000-000000000000' AND a.org_id=$3) OR ($3::uuid='00000000-0000-0000-0000-000000000000' AND (EXISTS (SELECT 1 FROM partner_delivered_documents p WHERE p.document_id=d.id AND p.application_id=a.id) OR (a.submitted_at IS NOT NULL AND a.status<>'DRAFT'
 AND NOT EXISTS(SELECT 1 FROM assistance_prepared_documents p WHERE p.id=d.id AND p.request_id IS NOT NULL AND p.bank_transferred_at IS NULL)))))`, params.ApplicationID, params.DocumentID, params.OrgID).Scan(&document.FileName, &bucket, &key, &size, &expectedHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.DocumentContent{}, domain.ErrDocumentNotFound
	}
	if err != nil {
		return model.DocumentContent{}, fmt.Errorf("fetch document metadata: %w", err)
	}
	if r.storage == nil || bucket == "" || size <= 0 || size > 5*1024*1024 {
		return model.DocumentContent{}, storage.ErrUnavailable
	}
	reader, err := r.storage.Get(ctx, bucket, key)
	if err != nil {
		return model.DocumentContent{}, storage.ErrUnavailable
	}
	defer func() { _ = reader.Close() }()
	content, err := io.ReadAll(io.LimitReader(reader, size+1))
	hash := sha256.Sum256(content)
	if err != nil || int64(len(content)) != size || hex.EncodeToString(hash[:]) != expectedHash {
		return model.DocumentContent{}, storage.ErrUnavailable
	}
	document.Content = content
	return document, nil
}

// Record only documents in the committed transmission snapshot, in the same
// transaction as its outbox event. Local APPLY deliberately does not call this.
func markDocumentTransfers(ctx context.Context, tx Tx, documents []model.ApplicationDocument) error {
	ids := make([]uuid.UUID, 0, len(documents))
	for _, d := range documents {
		ids = append(ids, d.ID)
	}
	_, err := tx.Exec(ctx, `UPDATE assistance_prepared_documents SET bank_transferred_at=COALESCE(bank_transferred_at,now()) WHERE id=ANY($1::uuid[]) AND applied_at IS NOT NULL`, ids)
	return err
}
