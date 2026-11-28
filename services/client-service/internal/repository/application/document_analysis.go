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
	result.ProfileVersion = documentanalysis.ProfileVersion
	err := r.readTransferredDocument(ctx, params, func() error {
		return r.db.QueryRow(ctx, `WITH allowed AS (
   SELECT d.id,d.sha256`+accessibleDocument+`
 ) SELECT d.id,d.sha256,COALESCE(j.state,'not_analyzed'),COALESCE(j.revision,0),j.completed_at,
          COALESCE(j.error_code,''),j.report
 FROM allowed d LEFT JOIN current_document_analysis_jobs j
 ON j.application_document_id=d.id AND j.sha256=d.sha256 AND j.profile_version=$5 AND $6`,
			params.ApplicationID, params.DocumentID, params.OrgID, params.AllowPartnerIntake, documentanalysis.ProfileVersion, r.analysisMode == "on").Scan(
			&result.DocumentID, &result.SHA256, &result.State, &result.Revision, &result.CompletedAt, &result.ErrorCode, &result.Report)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return model.DocumentAnalysis{}, domain.ErrDocumentNotFound
	}
	if err != nil {
		return model.DocumentAnalysis{}, fmt.Errorf("read document analysis: %w", err)
	}
	return result, nil
}
