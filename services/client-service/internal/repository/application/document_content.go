package application

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
)

const accessibleDocument = ` FROM application_documents d JOIN applications a ON a.id=d.application_id
 WHERE d.id=$2 AND d.application_id=$1 AND (
   ($3::uuid<>'00000000-0000-0000-0000-000000000000' AND a.org_id=$3)
   OR ($3::uuid='00000000-0000-0000-0000-000000000000' AND d.bank_transferred_sha256=d.sha256
       AND CASE WHEN EXISTS (SELECT 1 FROM partner_delivered_documents p WHERE p.application_id=a.id AND p.document_id=d.id)
                THEN $4::boolean ELSE a.submitted_at IS NOT NULL AND a.status<>'DRAFT' END)
 )`

func (r *Repository) GetDocumentContent(ctx context.Context, params model.GetDocumentContentParams) (model.DocumentContent, error) {
	var document model.DocumentContent
	var bucket, key, expectedHash string
	var size int64
	err := r.readTransferredDocument(ctx, params, func() error {
		return r.db.QueryRow(ctx, `SELECT d.file_name,d.storage_bucket,d.storage_key,d.size_bytes,d.sha256`+accessibleDocument,
			params.ApplicationID, params.DocumentID, params.OrgID, params.AllowPartnerIntake).Scan(&document.FileName, &bucket, &key, &size, &expectedHash)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return model.DocumentContent{}, domain.ErrDocumentNotFound
	}
	if err != nil {
		return model.DocumentContent{}, fmt.Errorf("fetch document metadata: %w", err)
	}
	content, err := storage.ReadOriginal(ctx, r.storage, bucket, key, expectedHash, size)
	if err != nil {
		return model.DocumentContent{}, storage.ErrUnavailable
	}
	document.Content = content
	return document, nil
}

// Record only documents in the committed transmission snapshot, in the same
// transaction as its outbox event. Local APPLY deliberately does not call this.
func markDocumentTransfers(ctx context.Context, tx Tx, applicationID, eventID uuid.UUID, documents []model.ApplicationDocument) error {
	ids := make([]uuid.UUID, 0, len(documents))
	hashes := make([]string, 0, len(documents))
	for _, d := range documents {
		hashes = append(hashes, d.Sha256)
		ids = append(ids, d.ID)
	}
	if err := markPresented(ctx, tx, applicationID, eventID, ids, hashes); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE assistance_prepared_documents SET bank_transferred_at=COALESCE(bank_transferred_at,now()) WHERE id=ANY($1::uuid[]) AND applied_at IS NOT NULL`, ids)
	return err
}
