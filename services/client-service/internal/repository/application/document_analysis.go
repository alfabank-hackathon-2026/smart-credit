package application

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/documentanalysis"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

func (r *Repository) GetDocumentAnalysis(ctx context.Context, params model.GetDocumentContentParams) (model.DocumentAnalysis, error) {
	var result model.DocumentAnalysis
	var pendingReply bool
	result.ProfileVersion = documentanalysis.ProfileVersion
	read := func() error {
		return r.db.QueryRow(ctx, `WITH allowed AS (
   SELECT d.id,d.sha256`+accessibleDocument+`
 ) SELECT d.id,d.sha256,COALESCE(j.state,'not_analyzed'),COALESCE(j.revision,0),j.completed_at,
          COALESCE(j.error_code,''),j.report,
          ARRAY(SELECT DISTINCT e.baseline_id FROM document_reply_evidence e
                JOIN application_documents original ON original.id=e.baseline_id AND original.sha256=e.baseline_sha256
                WHERE e.reply_id=d.id AND e.reply_sha256=d.sha256 AND original.application_id=$1
                AND ($3::uuid<>'00000000-0000-0000-0000-000000000000' OR
                     (original.bank_transferred_sha256=original.sha256 AND ($4 OR NOT EXISTS (
                       SELECT 1 FROM partner_delivered_documents p WHERE p.application_id=$1 AND p.document_id=original.id))))
                ORDER BY e.baseline_id),
          EXISTS(SELECT 1 FROM document_reply_backfill WHERE application_id=$1)
 FROM allowed d LEFT JOIN current_document_analysis_jobs j
 ON j.application_document_id=d.id AND j.sha256=d.sha256 AND j.profile_version=$5 AND $6`,
			params.ApplicationID, params.DocumentID, params.OrgID, params.AllowPartnerIntake, documentanalysis.ProfileVersion, r.analysisMode == "on").Scan(
			&result.DocumentID, &result.SHA256, &result.State, &result.Revision, &result.CompletedAt, &result.ErrorCode, &result.Report, &result.ReplyToDocumentIDs, &pendingReply)
	}
	err := r.readTransferredDocument(ctx, params, read)
	if err == nil && pendingReply {
		if err = r.restoreDocumentTransfers(ctx, &params.ApplicationID); err == nil {
			err = read()
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return model.DocumentAnalysis{}, domain.ErrDocumentNotFound
	}
	if err != nil {
		return model.DocumentAnalysis{}, fmt.Errorf("read document analysis: %w", err)
	}
	return result, nil
}
