package caserepository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protojson"

	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/model"
	loanrepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/loan"
)

const getCaseQuery = `
SELECT
    cases.id,
    cases.status,
    cases.product_id,
    cases.product_name,
    cases.product_version,
    cases.company_snapshot->>'inn',
    cases.company_snapshot->>'name',
    cases.company_snapshot->>'okved',
    (cases.company_snapshot->>'registered_at')::date,
    COALESCE((cases.company_snapshot->'revenue_12m'->>'amount_kopecks')::bigint, 0),
    COALESCE((cases.company_snapshot->'profit_12m'->>'amount_kopecks')::bigint, 0),
    COALESCE((cases.company_snapshot->'obligations'->>'amount_kopecks')::bigint, 0),
    cases.requested_amount_kopecks,
    cases.requested_term_months,
    cases.purpose_tag,
    COALESCE(cases.application_snapshot->>'purpose_description',''),
    COALESCE((
        SELECT array_agg(document->>'document_type' ORDER BY ordinality)
        FROM jsonb_array_elements(cases.documents_snapshot)
            WITH ORDINALITY AS documents(document, ordinality)
    ), ARRAY[]::text[]),
    cases.documents_snapshot,
    company_check.id IS NOT NULL OR credit_check.id IS NOT NULL,
    COALESCE(
        CASE WHEN company_check.outcome = 'SUCCESS'
            THEN replace(company_check.result->>'status', 'COMPANY_STATUS_', '')
        END,
        'UNKNOWN'
    ),
    CASE WHEN company_check.outcome = 'SUCCESS'
        THEN (company_check.result->>'registered_at')::date
    END,
    CASE WHEN company_check.outcome = 'SUCCESS'
        THEN company_check.result->>'okved'
    END,
    COALESCE(
        CASE WHEN credit_check.outcome = 'SUCCESS'
            THEN (credit_check.result->'total_debt'->>'amount_kopecks')::bigint
        END,
        0
    ),
    COALESCE(
        CASE WHEN credit_check.outcome = 'SUCCESS'
            THEN (credit_check.result->>'overdue_count_12m')::integer
        END,
        0
    ),
    COALESCE(
        CASE WHEN credit_check.outcome = 'SUCCESS'
            THEN (credit_check.result->>'max_overdue_days')::integer
        END,
        0
    ),
    NULLIF(concat_ws(', ', company_check.error_code, credit_check.error_code), ''),
    latest_score.score,
    latest_score.grade,
    latest_score.reasons,
    latest_score.model_version,
    latest_score.feature_schema_version,
    current_attempt.id,
    current_attempt.input_revision,
    current_attempt.as_of_date,
    current_attempt.status,
    current_attempt.response,
    cases.triggered_rules,
    cases.recommendation,
    cases.assignee_id,
    active_info_request.id,
    active_info_request.message,
    active_info_request.required_fields,
    active_info_request.required_document_types,
    active_info_request.created_at,
    active_offer.id,
    active_offer.kind,
    active_offer.product_id,
    active_offer.product_version,
    active_offer.product_name,
    active_offer.amount_kopecks,
    active_offer.term_months,
    active_offer.rate_bps,
    active_offer.expires_at,
    active_offer.explanation,
    cases.public_reason,
    cases.audit_version,
    cases.created_at,
    cases.updated_at,
    cases.version,
    cases.company_snapshot,
    cases.requirements_reference_date,
    COALESCE(pinned_product.requirements_policy_version, ''),
    pinned_product.id IS NOT NULL,
    COALESCE(pinned_product.purpose_tags, '{}'::text[]),
    COALESCE(pinned_product.required_document_types, '{}'::text[]),
    COALESCE(pinned_product.min_amount_kopecks, 0),
    COALESCE(pinned_product.max_amount_kopecks, 0),
    COALESCE(pinned_product.min_term_months, 0),
    COALESCE(pinned_product.max_term_months, 0),
    active_info_request.requirements,
    (SELECT details->>'submission_channel' FROM audit_log
     WHERE case_id=cases.id AND case_version=1 AND action='APPLICATION_SUBMITTED'
     ORDER BY occurred_at,id LIMIT 1)
FROM cases
LEFT JOIN products AS pinned_product
    ON pinned_product.id = cases.product_id AND pinned_product.version = cases.product_version
LEFT JOIN LATERAL (
    SELECT id, outcome, result, error_code
    FROM enrichment_results
    WHERE case_id = cases.id AND source = 'COMPANY'
    ORDER BY created_at DESC, id DESC
    LIMIT 1
) AS company_check ON true
LEFT JOIN LATERAL (
    SELECT id, outcome, result, error_code
    FROM enrichment_results
    WHERE case_id = cases.id AND source = 'CREDIT_HISTORY'
    ORDER BY created_at DESC, id DESC
    LIMIT 1
) AS credit_check ON true
LEFT JOIN LATERAL (
    SELECT score, grade, reasons, model_version, feature_schema_version
    FROM score_results
    WHERE case_id = cases.id AND attempt_id IS NULL
        AND cases.current_scoring_attempt_id IS NULL
        AND cases.scoring_input_revision = 1
    ORDER BY created_at DESC, id DESC
    LIMIT 1
) AS latest_score ON true
LEFT JOIN scoring_attempts AS current_attempt
    ON current_attempt.id = cases.current_scoring_attempt_id
    AND current_attempt.input_revision = cases.scoring_input_revision
LEFT JOIN LATERAL (
    SELECT id, message, required_fields, required_document_types, created_at, requirements
    FROM info_requests
    WHERE case_id = cases.id AND status = 'OPEN'
    ORDER BY created_at DESC, id DESC
    LIMIT 1
) AS active_info_request ON true
LEFT JOIN LATERAL (
    SELECT
        id,
        kind,
        product_id,
        product_version,
        product_name,
        amount_kopecks,
        term_months,
        rate_bps,
        expires_at,
        explanation
    FROM offers
    WHERE case_id = cases.id
        AND status = 'AVAILABLE'
        AND expires_at > now()
    ORDER BY created_at DESC, id DESC
    LIMIT 1
) AS active_offer ON true
WHERE cases.id = $1`

func (r *Repository) GetCase(
	ctx context.Context,
	caseID uuid.UUID,
) (model.Case, bool, error) {
	caseItem, err := scanCase(transaction.QueryerFromContext(ctx, r.db).QueryRow(ctx, getCaseQuery, caseID))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Case{}, false, nil
	}
	if err != nil {
		return model.Case{}, false, fmt.Errorf("scan case: %w", err)
	}

	q := transaction.QueryerFromContext(ctx, r.db)
	var request, terms []byte
	var sourceNegotiation, sourceDecision *uuid.UUID
	var sourceProposal *int64
	var offerID *uuid.UUID
	if caseItem.Offer != nil {
		offerID = &caseItem.Offer.ID
	}
	err = q.QueryRow(ctx, `SELECT c.loan_id,c.application_snapshot->'credit_request',
      o.credit_terms,o.source_negotiation_id,o.source_proposal_version,o.source_decision_id
      FROM cases c LEFT JOIN offers o ON o.case_id=c.id AND o.id=$2
      WHERE c.id=$1`, caseID, offerID).Scan(&caseItem.LoanID, &request, &terms, &sourceNegotiation, &sourceProposal, &sourceDecision)
	if err != nil {
		return model.Case{}, false, err
	}
	if len(request) > 0 && string(request) != "null" {
		caseItem.CreditRequest = new(commonpb.CreditRequest)
		if err = protojson.Unmarshal(request, caseItem.CreditRequest); err != nil {
			return model.Case{}, false, err
		}
	}
	if caseItem.Offer != nil {
		caseItem.Offer.SourceNegotiationID = sourceNegotiation
		caseItem.Offer.SourceProposalVersion = sourceProposal
		caseItem.Offer.SourceDecisionID = sourceDecision
	}
	if caseItem.Offer != nil && len(terms) > 0 {
		caseItem.Offer.CreditTerms = new(domain.Terms)
		if err = json.Unmarshal(terms, caseItem.Offer.CreditTerms); err != nil {
			return model.Case{}, false, err
		}
	}
	caseItem.Securities, err = loanrepository.New(q).Securities(ctx, caseID)
	if err != nil {
		return model.Case{}, false, err
	}
	return caseItem, true, nil
}
