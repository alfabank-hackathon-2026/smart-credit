package assessmenthandler

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistanthelp"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	auth "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/middleware/auth"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/model"
	getcase "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/get"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/receive"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/validation"
)

func (h *Handler) scopedFacts(ctx context.Context, id uuid.UUID, s assistanthelp.HelpScope, v *assistanthelp.View) error {
	if s.List && s.Financial {
		if s.Requirements {
			if err := h.helpRequirements(ctx, id, v, true); err != nil {
				return err
			}
		}
		var raw []byte
		err := h.db.QueryRow(ctx, `SELECT `+assistanthelp.FinancialPickerSQL+`
 FROM (SELECT a.result,jsonb_typeof(c.assessment_input->'preferences')='object' AS has_preferences FROM cases c
 LEFT JOIN assessments a ON a.case_id=c.id AND a.input_revision=c.scoring_input_revision AND a.assessment_generation=c.assessment_generation
 WHERE c.id=$1 AND c.version=$2) src`, id, v.Version, s.FinancialTask).Scan(&raw)
		if err != nil {
			return err
		}
		return v.SetFinancialPicker(raw, pb.Audience_AUDIENCE_ANALYST)
	}

	if s.Workflow {
		kase := model.Case{Status: model.CaseStatus(v.Status)}
		if err := h.db.QueryRow(ctx, `SELECT assignee_id FROM cases WHERE id=$1 AND version=$2`, id, v.Version).Scan(&kase.AssigneeID); err != nil {
			return err
		}
		user, _ := auth.UserID(ctx)
		var allowed []string
		for _, a := range getcase.AllowedActions(kase, user) {
			allowed = append(allowed, string(a))
		}
		v.Interface = assistanthelp.CommandContext("ANALYST_CASE", nil, allowed, false)
	}
	if s.SourceReview {
		if err := h.financialSourceReview(ctx, id, v); err != nil {
			return err
		}
		if len(s.QuoteFields) > 0 {
			if err := h.financialQuotes(ctx, id, s.QuoteFields, v); err != nil {
				return err
			}
		}
		if !s.Financial && !s.Coverage {
			return nil
		}
	}
	return h.caseFacts(ctx, id, s, v)
}

func (h *Handler) caseFacts(ctx context.Context, id uuid.UUID, s assistanthelp.HelpScope, v *assistanthelp.View) error {
	if s.Financial || s.Workflow && v.Status == "MANUAL_REVIEW" {
		if err := h.helpAssessment(ctx, id, s, v); err != nil {
			return err
		}
	}
	if s.NeedsPurchase() || s.Decision {
		var prefs []byte
		err := h.db.QueryRow(ctx, `SELECT CASE WHEN $3 THEN assessment_input->'preferences' END,CASE WHEN $4 THEN COALESCE(public_reason,'') ELSE '' END FROM cases WHERE id=$1 AND version=$2`, id, v.Version, s.NeedsPurchase(), s.Decision).Scan(&prefs, &v.Reason)
		if err != nil {
			return err
		}
		if len(prefs) > 0 {
			if err = json.Unmarshal(prefs, &v.Preferences); err != nil {
				return err
			}
		}
	}
	if s.Requirements || s.Workflow && v.Status == "NEEDS_INFO" {
		if err := h.helpRequirements(ctx, id, v, s.Requirements); err != nil {
			return err
		}
	}
	if !s.NeedsOffer() || (v.Status != "OFFER" && v.Status != "COUNTER_OFFER" && v.Status != "OFFER_ACCEPTED" && v.Status != "SIGNING") {
		return nil
	}
	var o pb.OfferContext
	var expiry time.Time
	err := h.db.QueryRow(ctx, `SELECT id::text,product_name,amount_kopecks,term_months,rate_bps,expires_at,COALESCE(credit_terms->>'financing_mode','SINGLE') FROM offers WHERE case_id=$1 AND status='AVAILABLE' AND expires_at>now() ORDER BY created_at DESC,id DESC LIMIT 1`, id).Scan(&o.Id, &o.ProductName, &o.AmountKopecks, &o.TermMonths, &o.RateBps, &expiry, &o.FinancingMode)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	o.ExpiresAt = timestamppb.New(expiry)
	v.Offer = &o
	return nil
}

func (h *Handler) helpRequirements(ctx context.Context, id uuid.UUID, v *assistanthelp.View, needPlan bool) error {
	var active string
	var kinds []string
	var raw []byte
	err := h.db.QueryRow(ctx, `SELECT id::text,required_document_types,requirements FROM info_requests WHERE case_id=$1 AND status='OPEN' ORDER BY created_at DESC,id DESC LIMIT 1`, id).Scan(&active, &kinds, &raw)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil {
		v.ActiveRequestIDs = []string{active}
		var items []json.RawMessage
		if len(raw) > 0 {
			if err = json.Unmarshal(raw, &items); err != nil {
				return err
			}
		}
		if len(items) == 0 {
			v.LegacyRequiredTypes = append([]string{}, kinds...)
		}
		for _, item := range items {
			var q commonpb.Requirement
			if err = protojson.Unmarshal(item, &q); err != nil {
				return err
			}
			v.Requirements = append(v.Requirements, assistanthelp.Requirement{ID: q.Id, Label: q.Label, Reason: q.Reason, IsDocument: q.Kind == commonpb.RequirementKind_REQUIREMENT_KIND_DOCUMENT, Provided: q.Status == commonpb.RequirementStatus_REQUIREMENT_STATUS_PROVIDED})
		}
	}
	if !needPlan {
		return nil
	}
	// Reuse the same pinned rule evaluator as the case owner, with the inputs the
	// rule requires. Exclude file names, storage locators and the contents.
	var input validation.Snapshot
	var product validation.Product
	err = h.db.QueryRow(ctx, `SELECT CASE WHEN COALESCE(p.requirements_policy_version,'')<>'' THEN c.company_snapshot END,
 COALESCE((SELECT jsonb_agg(jsonb_strip_nulls(jsonb_build_object(
 'document_id',COALESCE(d->'document_id',d->'id'),'document_type',d->'document_type','sha256',d->'sha256','uploaded_at',d->'uploaded_at','is_mock',d->'is_mock',
 'requirement_id',d->'requirement_id','coverage_period',d->'coverage_period')) ORDER BY n) FROM jsonb_array_elements(c.documents_snapshot) WITH ORDINALITY AS docs(d,n)),'[]'::jsonb),
 c.requirements_reference_date,c.requested_amount_kopecks,c.requested_term_months,c.purpose_tag,COALESCE(c.application_snapshot->>'purpose_description',''),
 p.id IS NOT NULL,COALESCE(p.requirements_policy_version,''),COALESCE(p.purpose_tags,'{}'),COALESCE(p.required_document_types,'{}'),COALESCE(p.min_amount_kopecks,0),COALESCE(p.max_amount_kopecks,0),COALESCE(p.min_term_months,0),COALESCE(p.max_term_months,0)
 FROM cases c LEFT JOIN products p ON p.id=c.product_id AND p.version=c.product_version WHERE c.id=$1 AND c.version=$2`, id, v.Version).Scan(&input.CompanyJSON, &input.DocumentsJSON, &input.ReferenceDate, &input.AmountKopecks, &input.TermMonths, &input.PurposeTag, &input.PurposeDescription, &product.Found, &product.PolicyVersion, &product.PurposeTags, &product.RequiredDocumentTypes, &product.MinAmountKopecks, &product.MaxAmountKopecks, &product.MinTermMonths, &product.MaxTermMonths)
	if err != nil {
		return err
	}
	if product.PolicyVersion != "" {
		v.RequirementsPlan = validation.Evaluate(input, product).Plan
	}
	var docs []receive.DocumentSnapshot
	if err = json.Unmarshal(input.DocumentsJSON, &docs); err != nil {
		return err
	}
	for _, d := range docs {
		doc := &pb.DocumentContext{Id: d.DocumentID, DocumentType: d.DocumentType, RequirementId: d.RequirementID, IsMock: d.IsMock, UploadedAt: timestamppb.New(d.UploadedAt), SourceRef: "document:" + d.DocumentID, State: "PROVIDED"}
		if d.CoveragePeriod != nil {
			doc.PeriodFrom = d.CoveragePeriod.From
			doc.PeriodTo = d.CoveragePeriod.To
		}
		v.Documents = append(v.Documents, doc)
	}
	return nil
}

func (h *Handler) helpAssessment(ctx context.Context, id uuid.UUID, s assistanthelp.HelpScope, v *assistanthelp.View) error {
	var raw []byte
	err := h.db.QueryRow(ctx, `SELECT CASE WHEN $5 THEN `+assistanthelp.FinancialSQL+`
 ELSE jsonb_build_object('checks',jsonb_build_object('conclusion',src.result->'checks'->'conclusion'),'valid_until',src.result->'valid_until') END
 FROM cases c LEFT JOIN assessments a ON a.case_id=c.id AND a.input_revision=c.scoring_input_revision AND a.assessment_generation=c.assessment_generation
 CROSS JOIN LATERAL (SELECT a.result AS result,true AS include_internal) src WHERE c.id=$1 AND c.version=$2`, id, v.Version, s.FinancialTask, s.TargetIDs, s.Financial).Scan(&raw)
	if err != nil {
		return err
	}
	if len(raw) > 0 {
		var result assessment.Result
		if err = json.Unmarshal(raw, &result); err != nil {
			return err
		}
		if s.Financial {
			p := assessment.Public(result)
			p.Changes = result.Changes
			v.Public = &p
			v.Checks = &result.Checks
			v.Risk = &result.Risk
			v.OriginalFailureCodes = result.OriginalFailureCodes
		} else if result.ValidUntil.After(time.Now()) {
			v.Checks = &result.Checks
		}
	}
	return nil
}

func (h *Handler) financialSourceReview(ctx context.Context, id uuid.UUID, v *assistanthelp.View) error {
	var review assistanthelp.FinancialSourceReview
	err := h.db.QueryRow(ctx, `SELECT a.result->>'assessment_id',(a.result->>'valid_until')::timestamptz,
		COALESCE(a.result->'issues' @> '[{"code":"SOURCE_CONFLICT"}]'::jsonb,false)
		FROM cases c JOIN assessments a ON a.case_id=c.id AND a.input_revision=c.scoring_input_revision AND a.assessment_generation=c.assessment_generation
		WHERE c.id=$1 AND c.version=$2 AND a.result->>'assessment_id'<>'' AND (a.result->>'valid_until')::timestamptz>now()`, id, v.Version).Scan(&review.AssessmentID, &review.ValidUntil, &review.Conflict)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	v.SourceReview = &review
	return nil
}

func (h *Handler) financialQuotes(ctx context.Context, id uuid.UUID, fields []string, v *assistanthelp.View) error {
	const terms = `SELECT id,label,valid_until,CASE WHEN 'rate'=ANY($3) THEN rate END, CASE WHEN 'amount'=ANY($3) THEN amount END,
		CASE WHEN 'term'=ANY($3) THEN term END,CASE WHEN 'monthly_payment'=ANY($3) THEN payment END FROM (`
	const active = `SELECT o.id::text AS id,o.product_name AS label,o.expires_at AS valid_until,o.rate_bps::bigint AS rate,
		o.amount_kopecks AS amount,o.term_months::bigint AS term,NULL::bigint AS payment FROM offers o JOIN cases c ON o.case_id=c.id
		WHERE c.id=$1 AND c.version=$2 AND o.status='AVAILABLE' AND o.expires_at>now() ORDER BY o.created_at DESC,o.id DESC LIMIT 1) q`
	const prospective = `SELECT item->>'candidate_id' AS id,item->>'product_name' AS label,(a.result->>'valid_until')::timestamptz AS valid_until,
		(item#>>'{schedule,rate_bps}')::bigint AS rate,(item#>>'{schedule,amount_kopecks}')::bigint AS amount,
		(item#>>'{schedule,term_months}')::bigint AS term,(item#>>'{schedule,payment_kopecks}')::bigint AS payment
		FROM cases c JOIN assessments a ON a.case_id=c.id AND a.input_revision=c.scoring_input_revision AND a.assessment_generation=c.assessment_generation
		CROSS JOIN LATERAL jsonb_array_elements(NULLIF(a.result->'candidates','null'::jsonb)) WITH ORDINALITY AS items(item,n)
		WHERE c.id=$1 AND c.version=$2 AND (a.result->>'valid_until')::timestamptz>now() AND item->>'candidate_id'<>'' ORDER BY n LIMIT 3) q`
	final := v.Status == "OFFER" || v.Status == "COUNTER_OFFER" || v.Status == "OFFER_ACCEPTED" || v.Status == "SIGNING"
	query := terms + prospective
	if final {
		query = terms + active
	}
	rows, err := h.db.Query(ctx, query, id, v.Version, fields)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		q := assistanthelp.FinancialQuote{Final: final}
		if err := rows.Scan(&q.ID, &q.Label, &q.ValidUntil, &q.Rate, &q.Amount, &q.Term, &q.Payment); err != nil {
			return err
		}
		v.Quotes = append(v.Quotes, q)
	}
	return rows.Err()
}
