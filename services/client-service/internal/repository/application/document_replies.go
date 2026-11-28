package application

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

func markInfoTransfers(ctx context.Context, tx Tx, params model.ProvideInfoParams, eventID uuid.UUID, documents []model.ApplicationDocument) error {
	if err := markDocumentTransfers(ctx, tx, params.ApplicationID, eventID, documents); err != nil {
		return err
	}
	var ids []uuid.UUID
	var hashes []string
	for _, doc := range documents {
		if !params.DocumentsSpecified || slices.Contains(params.DocumentIDs, doc.ID) {
			ids = append(ids, doc.ID)
			hashes = append(hashes, doc.Sha256)
		}
	}
	return recordDocumentReplies(ctx, tx, params.ApplicationID, eventID, params.RequestID, ids, hashes, params.DocumentsSpecified)
}

// Record only the exact transmitted bytes and the baseline of the same request.
// Older senders included all attachments in their event. In that case an answer
// is unambiguous only when one new eligible original exists for the requirement.
func recordDocumentReplies(ctx context.Context, tx Tx, app, eventID, requestID uuid.UUID, ids []uuid.UUID, hashes []string, explicit bool) error {
	_, err := tx.Exec(ctx, `WITH requested AS (
		SELECT i.created_at, item->>'id' AS requirement_id, item->'document_ids' AS baseline,
		       NULLIF(item#>>'{period,from}','') AS date_from, NULLIF(item#>>'{period,to}','') AS date_to
		FROM info_requests i CROSS JOIN LATERAL jsonb_array_elements(i.requirements) item
		WHERE i.id=$2 AND i.application_id=$1 AND jsonb_typeof(item->'document_ids')='array'
	), originals AS (
		SELECT q.*,d.id AS original_id,d.sha256 AS original_hash,d.document_type
		FROM requested q JOIN application_documents d ON d.application_id=$1 AND q.baseline ? d.id::text
	), candidates AS (
		SELECT d.id,d.sha256,d.document_type,d.requirement_id,
		       count(*) OVER (PARTITION BY d.requirement_id,d.document_type) AS candidate_count
		FROM unnest($3::uuid[],$4::text[]) sent(id,sha)
		JOIN application_documents d ON d.id=sent.id AND d.application_id=$1 AND d.sha256=sent.sha
		JOIN requested q ON d.requirement_id=q.requirement_id
		WHERE ($5 OR d.uploaded_at>=q.created_at)
		  AND (q.date_from IS NULL OR d.coverage_from<=q.date_from::date)
		  AND (q.date_to IS NULL OR d.coverage_to>=q.date_to::date)
		  AND NOT EXISTS (SELECT 1 FROM originals o WHERE o.requirement_id=q.requirement_id AND (o.original_id=d.id OR o.original_hash=d.sha256))
	)
	INSERT INTO document_reply_evidence (reply_id,reply_sha256,baseline_id,baseline_sha256,request_id)
	SELECT c.id,c.sha256,o.original_id,o.original_hash,$2 FROM candidates c
	JOIN originals o ON o.requirement_id=c.requirement_id AND o.document_type=c.document_type
	WHERE ($5 OR c.candidate_count=1) AND EXISTS (SELECT 1 FROM document_reply_backfill WHERE event_id=$6)
	ON CONFLICT DO NOTHING`, app, requestID, ids, hashes, explicit, eventID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM document_reply_backfill WHERE event_id=$1`, eventID)
	return err
}
