package caserepository

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/model"
)

// GetSummary reads only the fields displayed by the analyst summary, including
// legacy scores from cases created before scoring attempts were introduced.
func (r *Repository) GetSummary(ctx context.Context, caseID uuid.UUID) (model.Case, bool, error) {
	const query = `
SELECT c.id, c.version, c.status, c.product_name, c.purpose_tag, c.triggered_rules, s.grade, s.reasons
FROM cases c
LEFT JOIN scoring_attempts a ON a.id = c.current_scoring_attempt_id
    AND a.input_revision = c.scoring_input_revision AND a.status = 'ASSESSED'
LEFT JOIN LATERAL (
    SELECT grade, reasons FROM score_results WHERE case_id = c.id
      AND (attempt_id = a.id OR (attempt_id IS NULL AND c.current_scoring_attempt_id IS NULL AND c.scoring_input_revision = 1))
    ORDER BY created_at DESC, id DESC LIMIT 1
) s ON true
WHERE c.id = $1`
	var item model.Case
	var grade *model.ScoreGrade
	var reasons []byte
	err := transaction.QueryerFromContext(ctx, r.db).QueryRow(ctx, query, caseID).Scan(
		&item.ID, &item.Version, &item.Status, &item.ProductName, &item.Application.Purpose, &item.TriggeredRules, &grade, &reasons)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Case{}, false, nil
	}
	if err != nil {
		return model.Case{}, false, fmt.Errorf("read case summary: %w", err)
	}
	if grade != nil {
		decoded, err := decodeScoreReasons(reasons)
		if err != nil {
			return model.Case{}, false, fmt.Errorf("decode summary reasons: %w", err)
		}
		item.Score = &model.ScoreResult{AssessmentStatus: statusAssessed, Grade: *grade, Reasons: decoded}
	}
	return item, true, nil
}
