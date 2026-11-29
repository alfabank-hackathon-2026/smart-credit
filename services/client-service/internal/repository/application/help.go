package application

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/counterofferroute"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

// GetHelp loads the inputs of the existing draft and document rules. Every
// child query repeats the organization binding. It never reads file content,
// contact information, communications, scoring history or loan securities.
func (r *Repository) GetHelp(ctx context.Context, org, id uuid.UUID, needRequirements, workflow bool) (model.Application, error) {
	var app model.Application
	var product, company, plan []byte
	var amount *int64
	var term *int
	var purpose *string
	var signed bool
	err := r.db.QueryRow(ctx, `SELECT a.id,a.product_id,a.product_version,a.version,`+counterofferroute.StatusSQL+`,a.pending_action,
 CASE WHEN a.status='DRAFT' THEN company_snapshot END,
 CASE WHEN a.status='DRAFT' OR ($3 AND a.bank_requirements_plan IS NULL) THEN jsonb_build_object(
 'id',product_snapshot->'id','version',product_snapshot->'version','requirements_policy_version',product_snapshot->'requirements_policy_version',
 'purpose_tags',product_snapshot->'purpose_tags','min_amount',product_snapshot->'min_amount','max_amount',product_snapshot->'max_amount',
 'min_term_months',product_snapshot->'min_term_months','max_term_months',product_snapshot->'max_term_months','required_document_types',product_snapshot->'required_document_types') END,
 CASE WHEN a.status='DRAFT' THEN requested_amount_kopecks END,
 CASE WHEN a.status='DRAFT' THEN requested_term_months END,
 CASE WHEN a.status='DRAFT' THEN purpose_tag END,
 CASE WHEN a.status='DRAFT' THEN COALESCE(purpose_description,'') ELSE '' END,
 requirements_reference_date,CASE WHEN $3 THEN bank_requirements_plan END,
 CASE WHEN $4 AND a.status='FORMALIZING' THEN EXISTS(SELECT 1 FROM timeline_entries t WHERE t.application_id=a.id AND t.action='SIGN' AND (t.offer_id IS NULL OR t.offer_id=(SELECT o.id FROM offers o WHERE o.application_id=a.id ORDER BY o.received_at DESC,o.id DESC LIMIT 1))) ELSE false END
 FROM applications a WHERE a.id=$1 AND a.org_id=$2`, id, org, needRequirements, workflow).Scan(&app.ID, &app.ProductID, &app.ProductVersion, &app.Version, &app.Status, &app.PendingAction, &company, &product, &amount, &term, &purpose, &app.PurposeDescription, &app.RequirementsReferenceDate, &plan, &signed)
	if err != nil {
		return app, err
	}
	app.AllowedActions = allowedActions(app.Status, app.PendingAction, signed)
	if app.Status == statusTermsNegotiation {
		return app, nil
	}
	if !needRequirements && (!workflow || app.Status != statusDraft && app.Status != "NEEDS_INFO") {
		return app, nil
	}
	if app.Status == statusDraft {
		if err = decodeCompanySnapshot(company, &app.Company); err != nil {
			return app, err
		}
		app.DraftFields = &common.ApplicationFormPatch{TermMonths: term}
		if amount != nil {
			app.DraftFields.Amount = &common.Money{AmountKopecks: *amount, Currency: common.MoneyCurrencyRUB}
		}
		if purpose != nil {
			tag := common.PurposeTag(*purpose)
			app.DraftFields.Purpose = &tag
		}
		app.DraftFields.PurposeDescription = &app.PurposeDescription
		if amount != nil && term != nil && purpose != nil {
			app.Form = &model.ApplicationForm{AmountKopecks: *amount, TermMonths: *term, Purpose: *purpose, PurposeDescription: app.PurposeDescription}
		}
	}
	var q model.ApplicationInfoRequest
	err = r.db.QueryRow(ctx, `SELECT q.id,q.required_document_types,q.requirements FROM info_requests q JOIN applications a ON a.id=q.application_id WHERE a.id=$1 AND a.org_id=$2 AND q.is_active ORDER BY q.created_at DESC,q.id DESC LIMIT 1`, id, org).Scan(&q.ID, &q.RequiredDocumentTypes, &q.Requirements)
	if err == nil {
		app.InfoRequest = &q
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return app, err
	}
	if len(plan) > 0 {
		app.RequirementsPlan = new(commonpb.RequirementsPlan)
		if err = protojson.Unmarshal(plan, app.RequirementsPlan); err != nil {
			return app, err
		}
	}
	var snapshot productSnapshotJSON
	if len(product) > 0 {
		if err = json.Unmarshal(product, &snapshot); err != nil {
			return app, err
		}
		app.ProductSnapshot = snapshot.forVersion(app.ProductID, app.ProductVersion)
	}
	rows, err := r.db.Query(ctx, `SELECT d.id,d.document_type,d.sha256,d.is_mock,d.uploaded_at,d.requirement_id,d.coverage_from,d.coverage_to FROM application_documents d JOIN applications a ON a.id=d.application_id WHERE a.id=$1 AND a.org_id=$2 ORDER BY d.uploaded_at,d.id`, id, org)
	if err != nil {
		return app, err
	}
	defer rows.Close()
	for rows.Next() {
		var d model.ApplicationDocument
		if err = rows.Scan(&d.ID, &d.DocumentType, &d.Sha256, &d.IsMock, &d.UploadedAt, &d.RequirementID, &d.CoverageFrom, &d.CoverageTo); err != nil {
			return app, err
		}
		app.Documents = append(app.Documents, d)
	}
	if err = rows.Err(); err != nil {
		return app, err
	}
	if app.Status == statusDraft {
		planForm := app.Form
		if planForm == nil {
			planForm = draftPlanForm(amount, term, purpose, app.PurposeDescription, nil)
		}
		app.RequirementsPlan, err = buildPlan(app.Company, snapshot, planForm, app.Documents, app.RequirementsReferenceDate)
	}
	return app, err
}
