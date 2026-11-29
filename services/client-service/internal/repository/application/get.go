package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

func (r *Repository) Get(ctx context.Context, orgID, applicationID uuid.UUID) (model.Application, error) {
	var application model.Application
	var companySnapshot, productRaw, planRaw []byte
	var amount *int64
	var termMonths *int
	var purpose *string
	var hasSignature bool
	var creditRequest *common.CreditRequest

	err := r.db.QueryRow(ctx, `
		SELECT id, product_id, product_version, company_snapshot,
		       requested_amount_kopecks, requested_term_months, purpose_tag,
		       status, stage_label, next_action, pending_action, public_reason,
		       version, created_at, updated_at,
		       EXISTS (SELECT 1 FROM timeline_entries t WHERE t.application_id = applications.id AND t.action = 'SIGN' AND (t.offer_id IS NULL OR t.offer_id=(SELECT o.id FROM offers o WHERE o.application_id=applications.id ORDER BY o.received_at DESC,o.id DESC LIMIT 1))), product_snapshot, requirements_reference_date, bank_requirements_plan, purpose_description, credit_request, securities, COALESCE(loan_id,(SELECT l.id FROM client_loans l WHERE l.application_id=applications.id AND l.org_id=applications.org_id))
		FROM applications
		WHERE id = $1 AND org_id = $2`, applicationID, orgID).Scan(
		&application.ID, &application.ProductID, &application.ProductVersion, &companySnapshot,
		&amount, &termMonths, &purpose, &application.Status, &application.StageLabel,
		&application.NextAction, &application.PendingAction, &application.PublicReason,
		&application.Version, &application.CreatedAt, &application.UpdatedAt, &hasSignature, &productRaw, &application.RequirementsReferenceDate, &planRaw, &application.PurposeDescription, &creditRequest, &application.Securities, &application.LoanID,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Application{}, domain.ErrApplicationNotFound
	}
	if err != nil {
		return model.Application{}, fmt.Errorf("fetch application: %w", err)
	}

	if err := decodeCompanySnapshot(companySnapshot, &application.Company); err != nil {
		return model.Application{}, fmt.Errorf("decode company snapshot: %w", err)
	}
	if amount != nil || termMonths != nil || purpose != nil || creditRequest != nil || application.PurposeDescription != "" {
		draft := &common.ApplicationFormPatch{TermMonths: termMonths, CreditRequest: creditRequest}
		if amount != nil {
			draft.Amount = &common.Money{Currency: common.MoneyCurrencyRUB, AmountKopecks: *amount}
		}
		if purpose != nil {
			v := common.PurposeTag(*purpose)
			draft.Purpose = &v
		}
		if application.PurposeDescription != "" {
			draft.PurposeDescription = &application.PurposeDescription
		}
		application.DraftFields = draft
	}
	if amount != nil && termMonths != nil && purpose != nil {
		application.Form = &model.ApplicationForm{
			AmountKopecks:      *amount,
			TermMonths:         *termMonths,
			Purpose:            *purpose,
			PurposeDescription: application.PurposeDescription,
			CreditRequest:      creditRequest,
		}
	}

	waiting, err := r.waitingReview(ctx, &application, hasSignature)
	if err != nil {
		return model.Application{}, err
	}
	if waiting {
		return application, nil
	}
	application.Documents, err = loadDocuments(ctx, r.db, applicationID)
	if err != nil {
		return model.Application{}, err
	}
	application.InfoRequest, err = r.infoRequest(ctx, applicationID)
	if err != nil {
		return model.Application{}, err
	}
	application.Offer, err = r.offer(ctx, applicationID, application.Status)
	if err != nil {
		return model.Application{}, err
	}
	if len(planRaw) > 0 {
		application.RequirementsPlan = &commonpb.RequirementsPlan{}
		if err := protojson.Unmarshal(planRaw, application.RequirementsPlan); err != nil {
			return model.Application{}, fmt.Errorf("decode bank plan: %w", err)
		}
	}
	var product productSnapshotJSON
	if err := json.Unmarshal(productRaw, &product); err != nil {
		return model.Application{}, fmt.Errorf("decode product snapshot: %w", err)
	}
	application.ProductSnapshot = product.forVersion(application.ProductID, application.ProductVersion)
	if application.Status == statusDraft {
		planForm := application.Form
		if planForm == nil {
			planForm = draftPlanForm(amount, termMonths, purpose, application.PurposeDescription, creditRequest)
		}
		application.RequirementsPlan, err = buildPlan(application.Company, product, planForm, application.Documents, application.RequirementsReferenceDate)
		if err != nil {
			return model.Application{}, err
		}
	}
	if application.RequirementsPlan != nil && application.Status != statusDraft {
		application.RequirementsPlan.CanSubmit = false
	}
	application.AllowedActions = allowedActions(application.Status, application.PendingAction, hasSignature)
	if err := r.applyCollectionReadiness(ctx, &application); err != nil {
		return model.Application{}, err
	}
	return application, nil
}

func (r *Repository) applyCollectionReadiness(ctx context.Context, application *model.Application) error {
	if application.Status != statusDraft {
		return nil
	}
	linked, pending, err := collectionReadiness(ctx, r.db, application.ID)
	if err != nil {
		return err
	}
	if linked {
		application.AllowedActions = slices.DeleteFunc(application.AllowedActions, func(action string) bool { return action == "DELETE_DRAFT" || (pending && action == "SUBMIT") })
	}
	if pending && application.RequirementsPlan != nil {
		application.RequirementsPlan.CanSubmit = false
	}
	return nil
}

func decodeCompanySnapshot(raw []byte, company *model.Company) error {
	var snapshot companySnapshotJSON
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return err
	}
	if _, err := time.Parse(time.DateOnly, snapshot.RegisteredAt); err != nil {
		return err
	}
	*company = snapshotCompany(snapshot)
	return nil
}

func loadDocuments(ctx context.Context, db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, applicationID uuid.UUID,
) ([]model.ApplicationDocument, error) {
	rows, err := db.Query(ctx, `
		SELECT id, document_type, file_name, sha256, is_mock, uploaded_at, requirement_id, coverage_from, coverage_to, content_type, size_bytes
		FROM application_documents
		WHERE application_id = $1
		ORDER BY uploaded_at, id`, applicationID)
	if err != nil {
		return nil, fmt.Errorf("fetch application documents: %w", err)
	}
	defer rows.Close()

	documents := make([]model.ApplicationDocument, 0)
	for rows.Next() {
		var document model.ApplicationDocument
		if err := rows.Scan(&document.ID, &document.DocumentType, &document.FileName,
			&document.Sha256, &document.IsMock, &document.UploadedAt, &document.RequirementID, &document.CoverageFrom, &document.CoverageTo, &document.ContentType, &document.SizeBytes); err != nil {
			return nil, fmt.Errorf("scan application document: %w", err)
		}
		documents = append(documents, document)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate application documents: %w", err)
	}
	return documents, nil
}

func (r *Repository) infoRequest(ctx context.Context, applicationID uuid.UUID) (*model.ApplicationInfoRequest, error) {
	var request model.ApplicationInfoRequest
	err := r.db.QueryRow(ctx, `
		SELECT id, message, required_fields, required_document_types, created_at, requirements
		FROM info_requests
		WHERE application_id = $1 AND is_active
		ORDER BY created_at DESC, id DESC
		LIMIT 1`, applicationID).Scan(
		&request.ID, &request.Message, &request.RequiredFields,
		&request.RequiredDocumentTypes, &request.CreatedAt, &request.Requirements,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("fetch active info request: %w", err)
	}
	return &request, nil
}

func (r *Repository) offer(ctx context.Context, applicationID uuid.UUID, status string) (*model.ApplicationOffer, error) {
	var offer model.ApplicationOffer
	err := r.db.QueryRow(ctx, `
		SELECT id, kind, product_id, product_version, product_name,
		       amount_kopecks, term_months, rate_bps, explanation, expires_at, credit_terms,source_counteroffer
		FROM offers
		WHERE application_id = $1 AND (is_active OR $2 IN ('FORMALIZING', 'DISBURSED'))
		ORDER BY received_at DESC, id DESC
		LIMIT 1`, applicationID, status).Scan(
		&offer.ID, &offer.Kind, &offer.ProductID, &offer.ProductVersion,
		&offer.ProductName, &offer.AmountKopecks, &offer.TermMonths,
		&offer.RateBps, &offer.Explanation, &offer.ExpiresAt, &offer.CreditTerms, &offer.SourceCounteroffer,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("fetch application offer: %w", err)
	}
	return &offer, nil
}

func allowedActions(status string, pendingAction *string, hasSignature bool) []string {
	if pendingAction != nil {
		return []string{}
	}
	actions := make([]string, 0)
	switch status {
	case statusDraft:
		actions = append(actions, "EDIT_DRAFT", "DELETE_DRAFT", "UPLOAD_DOCUMENT", "SUBMIT")
	case statusNeedsInfo:
		actions = append(actions, "PROVIDE_INFO", "UPLOAD_DOCUMENT")
	case statusOfferAvailable:
		actions = append(actions, "ACCEPT_OFFER", "DECLINE_OFFER")
	case "FORMALIZING":
		if !hasSignature {
			actions = append(actions, "SIGN")
		}
	}
	if domain.CanCancelApplication(status, pendingAction, hasSignature) {
		actions = append(actions, "CANCEL")
	}
	return actions
}

func (r *Repository) waitingReview(ctx context.Context, application *model.Application, hasSignature bool) (bool, error) {
	// Cover delayed bank events: a live agency COUNTER is never a borrower offer.
	if application.Status == statusOfferAvailable {
		var intermediate bool
		if err := r.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM partner_applications p JOIN offers o ON o.application_id=p.application_id WHERE p.application_id=$1 AND o.is_active AND o.kind='COUNTER_OFFER')`, application.ID).Scan(&intermediate); err != nil {
			return false, err
		}
		if intermediate {
			application.Status = statusTermsNegotiation
		}
	}
	if application.Status == statusTermsNegotiation {
		application.Form = nil
		application.DraftFields = nil
		application.PurposeDescription = ""
		application.StageLabel = "Условия согласовываются"
		application.NextAction = ""
		application.PublicReason = nil
		application.Securities = nil
		application.Documents = []model.ApplicationDocument{}
		application.AllowedActions = allowedActions(application.Status, application.PendingAction, hasSignature)
		return true, nil
	}

	return false, nil
}
