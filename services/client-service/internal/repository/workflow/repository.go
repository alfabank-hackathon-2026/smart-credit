package workflow

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	flow "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/workflow"
	assistancepb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/origination"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/profile"
	apprepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/application"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/company"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/documentjobs"
	productrepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/product"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
)

const (
	statusStale          = "STALE"
	actionSubmit         = "SUBMIT"
	statusRejected       = "REJECTED"
	currencyRUB          = "RUB"
	statusAwaitingClient = "AWAITING_CLIENT"
	contextInfoResponse  = "INFO_RESPONSE"
	statusDraft          = "DRAFT"
	contextSubmission    = "SUBMISSION"
	statusApplied        = "APPLIED"
	actionAnswer         = "ANSWER"
)

type Repository struct {
	analysisMode string
	db           *pgxpool.Pool
	store        storage.Store
}

func (r *Repository) SetDocumentAnalysisMode(mode string) {
	r.analysisMode = mode
}

func New(db *pgxpool.Pool, store storage.Store) *Repository { return &Repository{db: db, store: store} }

type state struct {
	workspace   model.WorkflowWorkspace
	grant       *api.Grant
	application model.Application
}

func (r *Repository) Execute(ctx context.Context, c model.WorkflowCommand) (model.WorkflowWorkspace, error) {
	for attempt := 0; attempt < 3; attempt++ {
		result, err := r.executeOnce(ctx, c)
		if !errors.Is(err, domain.ErrScopeChanged) {
			return result, err
		}
	}
	return model.WorkflowWorkspace{}, domain.ErrScopeChanged
}

func (r *Repository) executeOnce(ctx context.Context, c model.WorkflowCommand) (model.WorkflowWorkspace, error) {
	var result model.WorkflowWorkspace
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		s, err := r.lock(ctx, tx, c)
		if err != nil {
			return err
		}
		if c.Action == "read" {
			result, err = privateWorkspace(ctx, tx, c, s.workspace)
			return err
		}
		if s.workspace.Assistance.ClosedAt != nil {
			return domain.ErrAssistanceClosed
		}
		if c.Key == uuid.Nil || c.Version <= 0 {
			return domain.WorkflowInvalid("INVALID_WORKFLOW_COMMAND", "Нужны ключ идемпотентности и версия объекта.")
		}
		if err = authorizeWorkflowReview(ctx, tx, c, s); err != nil {
			return err
		}
		input, err := json.Marshal(struct {
			Action               string
			Need                 *api.CreateNeed
			Recommendation       *flow.RecommendationInput
			RecommendationReview *flow.RecommendationReview
			Package              *flow.PackageInput
			PackageReview        *flow.PackageReview
			DocumentRequest      *model.DocumentRequestInput `json:"DocumentRequest,omitempty"`
			DocumentReview       *model.DocumentReview       `json:"DocumentReview,omitempty"`
			DocumentBindings     []model.DocumentBinding     `json:"DocumentBindings,omitempty"`
		}{c.Action, c.Need, c.Recommendation, c.RecommendationReview, c.Package, c.PackageReview, c.DocumentRequest, c.DocumentReview, c.DocumentBindings})
		if err != nil {
			return err
		}
		digest := sha256.Sum256(input)
		route := "workflow/" + c.AssistanceID.String() + "/" + c.Action
		tag, err := tx.Exec(ctx, `INSERT INTO idempotency_keys(actor_id,route,idempotency_key,request_hash,response_status,response_body,expires_at) VALUES($1,$2,$3,$4,200,'{}',now()+interval '24 hours') ON CONFLICT DO NOTHING`, c.Actor.UserID, route, c.Key, digest[:])
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			var hash, body []byte
			if err := tx.QueryRow(ctx, `SELECT request_hash,response_body FROM idempotency_keys WHERE actor_id=$1 AND route=$2 AND idempotency_key=$3`, c.Actor.UserID, route, c.Key).Scan(&hash, &body); err != nil {
				return err
			}
			if !bytes.Equal(hash, digest[:]) {
				return domain.ErrIdempotencyConflict
			}
			if err := json.Unmarshal(body, &result); err != nil {
				return err
			}
			if result.DocumentRequests == nil {
				result.DocumentRequests = []model.DocumentRequest{}
			}
			// A cached response is data, not authorization. Privacy may have
			// changed since the original command committed.
			result, err = privateWorkspace(ctx, tx, c, result)
			return err
		}
		switch c.Action {
		case "document-requests":
			err = r.createDocumentRequest(ctx, tx, c, &s)
		case "document-review":
			err = r.reviewRequestedDocument(ctx, tx, c, &s)
		case "need":
			err = r.updateNeed(ctx, tx, c, &s)
		case "recommendations":
			err = r.recommend(ctx, tx, c, &s)
		case "recommendation-review":
			err = r.reviewRecommendation(ctx, tx, c, &s)
		case "packages":
			err = r.preparePackage(ctx, tx, c, &s)
		case "package-review":
			err = r.reviewPackage(ctx, tx, c, &s)
		case "complete":
			if c.Agent || s.workspace.Application != nil || c.Version != s.workspace.Assistance.RequestVersion {
				return domain.ErrAssistanceVersion
			}
			s.workspace.Assistance, err = assistance.CompleteWorkflow(ctx, tx, c.AssistanceID, api.AssistanceCloseReasonNEEDCOMPLETED, c.Key)
		default:
			return domain.WorkflowInvalid("INVALID_WORKFLOW_COMMAND", "Неизвестная операция.")
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO assistance_workflow_audit(id,assistance_id,actor_id,action) VALUES($1,$2,$3,$4)`, uuid.New(), c.AssistanceID, c.Actor.UserID, c.Action); err != nil {
			return err
		}
		result, err = privateWorkspace(ctx, tx, c, s.workspace)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE idempotency_keys SET response_body=$4 WHERE actor_id=$1 AND route=$2 AND idempotency_key=$3`, c.Actor.UserID, route, c.Key, result)
		return err
	})
	return result, err
}

func (r *Repository) lock(ctx context.Context, tx pgx.Tx, c model.WorkflowCommand) (state, error) {
	var s state
	var org uuid.UUID
	var app *uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT org_id,application_id FROM client_assistances WHERE id=$1`, c.AssistanceID).Scan(&org, &app); errors.Is(err, pgx.ErrNoRows) {
		return s, domain.ErrAssistanceNotFound
	} else if err != nil {
		return s, err
	}
	if c.Agent && app != nil {
		var partnerCase bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM partner_applications WHERE application_id=$1)`, *app).Scan(&partnerCase); err != nil {
			return s, err
		}
		// This legacy response contains full borrower history and financial details.
		// A linked agent reads their sealed dossier and explicitly delegated tasks.
		if partnerCase {
			return s, domain.ErrAssistanceNotFound
		}
	}
	if !c.Agent && c.Actor.OrgID != org {
		return s, domain.ErrAssistanceNotFound
	}
	// Match the existing deletion order: application, assistance, grant, need.
	if app != nil {
		var version int64
		err := tx.QueryRow(ctx, `SELECT version FROM applications WHERE id=$1 AND org_id=$2 FOR UPDATE`, *app, org).Scan(&version)
		if errors.Is(err, pgx.ErrNoRows) {
			return s, domain.ErrAssistanceNotFound
		}
		if err != nil {
			return s, err
		}
	}
	a, err := assistance.LockWorkflow(ctx, tx, org, c.AssistanceID)
	if err != nil {
		return s, err
	}
	if (app == nil) != (a.Scope.ApplicationId == nil) || app != nil && *app != *a.Scope.ApplicationId {
		return s, domain.ErrScopeChanged
	}
	s.workspace.Assistance = a
	var g api.Grant
	err = tx.QueryRow(ctx, `SELECT id,version,assignment_id,agent_id,activated_at FROM client_assistance_grants WHERE assistance_id=$1 AND revoked_at IS NULL AND need_id=$2 AND application_id IS NOT DISTINCT FROM $3::uuid FOR UPDATE`, a.AssistanceId, a.Scope.NeedId, a.Scope.ApplicationId).Scan(&g.GrantId, &g.GrantVersion, &g.AssignmentId, &g.AgentId, &g.ActivatedAt)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return s, err
	}
	if err == nil {
		g.AssistanceId = a.AssistanceId
		g.AssistanceRequestId = a.AssistanceRequestId
		g.OrgId = org
		g.Scope = a.Scope
		g.Status = api.GrantStatusACTIVE
		s.grant = &g
	}
	if c.Agent && (s.grant == nil || g.AgentId != c.Actor.UserID || g.AssignmentId != c.AssignmentID || g.GrantId != c.GrantID || a.ClosedAt != nil) {
		return s, domain.ErrAssistanceNotFound
	}
	if c.Agent && c.PartnerID != uuid.Nil {
		if err := origination.LockAssistanceRepresentation(ctx, tx, org, c.AssistanceID, c.PartnerID); err != nil {
			return s, &domain.WorkflowError{Kind: kindForbidden, Code: "DOCUMENTED_AUTHORITY_REQUIRED", Detail: "Нужно действующее документальное основание представительства."}
		}
	}
	if err := r.loadWorkspace(ctx, tx, c, &s); err != nil {
		return s, err
	}
	return s, nil
}

func (r *Repository) loadWorkspace(ctx context.Context, tx pgx.Tx, c model.WorkflowCommand, s *state) error {
	n := &s.workspace.Need
	err := tx.QueryRow(ctx, `SELECT id,version,purpose,purpose_description,requested_amount_kopecks,requested_term_months,max_payment_kopecks,minimum_useful_amount_kopecks FROM credit_needs WHERE id=$1 AND org_id=$2 FOR UPDATE`, s.workspace.Assistance.Scope.NeedId, s.workspace.Assistance.OrgId).Scan(&n.NeedId, &n.NeedVersion, &n.Purpose, &n.PurposeDescription, &n.RequestedAmountKopecks, &n.RequestedTermMonths, &n.MaxPaymentKopecks, &n.MinimumUsefulAmountKopecks)
	if err != nil {
		return err
	}
	cp, err := company.New(tx).Fetch(ctx, s.workspace.Assistance.OrgId)
	if err != nil {
		return err
	}
	s.workspace.Profile = profile.ToHTTP(cp)
	s.workspace.ProfileVersion = cp.Version
	catalog, err := productrepo.New(tx).List(ctx, nil)
	if err != nil {
		return err
	}
	s.workspace.Products = make([]common.Product, 0, len(catalog.Items))
	// JSON conversion preserves the canonical generated model without importing HTTP handlers.
	for _, p := range catalog.Items {
		s.workspace.Products = append(s.workspace.Products, productPublic(p))
	}
	if c.Agent {
		check := checkRecommendation(s.workspace.Need, s.workspace.Products)
		s.workspace.RecommendationCheck = &check
	}
	if app := s.workspace.Assistance.Scope.ApplicationId; app != nil {
		value, err := apprepo.New(apprepo.Adapt(tx), r.store).Get(ctx, s.workspace.Assistance.OrgId, *app)
		if err != nil {
			return err
		}
		s.application = value
		public := applicationPublic(value)
		s.workspace.Application = &public
		if c.Agent && (value.Status == "CLOSED" || value.Status == statusRejected || value.Status == "DISBURSED" || value.PendingAction != nil && *value.PendingAction == "CANCEL_PENDING") {
			return domain.ErrAssistanceNotFound
		}
	}
	err = tx.QueryRow(ctx, `SELECT snapshot FROM assistance_recommendations WHERE assistance_id=$1 ORDER BY created_at DESC,id DESC LIMIT 1`, c.AssistanceID).Scan(&s.workspace.Recommendation)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	err = tx.QueryRow(ctx, `SELECT snapshot FROM assistance_change_sets WHERE assistance_id=$1 AND application_id=$2 ORDER BY created_at DESC,id DESC LIMIT 1`, c.AssistanceID, s.workspace.Assistance.Scope.ApplicationId).Scan(&s.workspace.ChangeSet)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	s.workspace.PreparedDocuments = []common.DocumentMetadata{}
	rows, err := tx.Query(ctx, `SELECT metadata FROM assistance_prepared_documents WHERE assistance_id=$1 AND application_id IS NOT DISTINCT FROM $2::uuid AND applied_at IS NULL AND expires_at>now() ORDER BY created_at,id`, c.AssistanceID, s.workspace.Assistance.Scope.ApplicationId)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var d common.DocumentMetadata
		if err := rows.Scan(&d); err != nil {
			return err
		}
		s.workspace.PreparedDocuments = append(s.workspace.PreparedDocuments, d)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	if err := loadDocumentRequests(ctx, tx, c.AssistanceID, s); err != nil {
		return err
	}
	if err := loadHistory(ctx, tx, c, s); err != nil {
		return err
	}
	r.freshness(s)
	if p := s.workspace.ChangeSet; p != nil && p.Status == statusAwaitingClient {
		for _, d := range p.Documents {
			if !slices.ContainsFunc(s.workspace.PreparedDocuments, func(v common.DocumentMetadata) bool { return v.Id == d.Id }) && (s.workspace.Application == nil || !slices.ContainsFunc(s.workspace.Application.Documents, func(v common.DocumentMetadata) bool { return v.Id == d.Id })) {
				p.Status = statusStale
				break
			}
		}
	}
	return nil
}

func loadHistory(ctx context.Context, tx pgx.Tx, c model.WorkflowCommand, s *state) error {
	var facts []*assistancepb.AssistanceMilestone
	if err := tx.QueryRow(ctx, `SELECT COALESCE(jsonb_agg(snapshot ORDER BY created_at,id),'[]'::jsonb) FROM assistance_milestones WHERE assistance_id=$1`, c.AssistanceID).Scan(&facts); err != nil {
		return err
	}
	history := []api.AssistanceHistoryItem{}
	for _, fact := range facts {
		if c.Agent && fact.GetAgentId() != c.Actor.UserID.String() {
			continue
		}
		application, _ := uuid.Parse(fact.GetApplicationId())
		resource, _ := uuid.Parse(fact.GetResourceId())
		history = append(history, api.AssistanceHistoryItem{Stage: api.AssistanceHistoryItemStage(fact.GetStage()), ApplicationId: application, ResourceId: resource, OccurredAt: fact.GetOccurredAt().AsTime()})
	}
	s.workspace.History = &history
	return nil
}

func productPublic(p model.Product) common.Product {
	value := common.Product{Id: p.ID, Version: p.Version, Code: p.Code, Name: p.Name, Description: p.Description, MinAmount: common.Money{Currency: currencyRUB, AmountKopecks: p.MinAmountKopecks}, MaxAmount: common.Money{Currency: currencyRUB, AmountKopecks: p.MaxAmountKopecks}, MinTermMonths: p.MinTermMonths, MaxTermMonths: p.MaxTermMonths, IndicativeRateBps: p.IndicativeRateBps, PurposeTags: []common.PurposeTag{}, RequiredDocumentTypes: []common.DocumentType{}}
	for _, v := range p.PurposeTags {
		value.PurposeTags = append(value.PurposeTags, common.PurposeTag(v))
	}
	for _, v := range p.RequiredDocumentTypes {
		value.RequiredDocumentTypes = append(value.RequiredDocumentTypes, common.DocumentType(v))
	}
	if p.FinancingModes != nil {
		value.FinancingModes = &p.FinancingModes
	}
	if p.SecurityKinds != nil {
		value.SecurityKinds = &p.SecurityKinds
	}
	if p.RequirementsPolicyVersion != nil {
		v := common.ProductRequirementsPolicyVersion(*p.RequirementsPolicyVersion)
		value.RequirementsPolicyVersion = &v
	}
	return value
}

func applicationPublic(a model.Application) common.ClientApplication {
	value := common.ClientApplication{DraftFields: a.DraftFields, Id: a.ID, ProductId: a.ProductID, ProductVersion: a.ProductVersion, Company: profile.ToHTTP(a.Company), Status: common.ClientStatus(a.Status), StageLabel: a.StageLabel, NextAction: a.NextAction, Version: a.Version, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt, Documents: []common.DocumentMetadata{}, AllowedActions: []common.ClientApplicationAllowedActions{}, LoanId: a.LoanID, PublicReason: a.PublicReason, RequirementsPlan: profile.PlanHTTP(a.RequirementsPlan)}
	for _, v := range a.AllowedActions {
		value.AllowedActions = append(value.AllowedActions, common.ClientApplicationAllowedActions(v))
	}
	for _, d := range a.Documents {
		value.Documents = append(value.Documents, common.DocumentMetadata{Id: d.ID, DocumentType: common.DocumentType(d.DocumentType), FileName: d.FileName, Sha256: d.Sha256, IsMock: d.IsMock, UploadedAt: d.UploadedAt, RequirementId: d.RequirementID, CoveragePeriod: profile.CoverageHTTP(d.CoverageFrom, d.CoverageTo), ContentType: &d.ContentType, SizeBytes: &d.SizeBytes})
	}
	if a.Form != nil {
		value.Form = &common.ApplicationForm{Amount: common.Money{Currency: currencyRUB, AmountKopecks: a.Form.AmountKopecks}, TermMonths: a.Form.TermMonths, Purpose: common.PurposeTag(a.Form.Purpose), PurposeDescription: &a.Form.PurposeDescription, CreditRequest: a.Form.CreditRequest}
	}
	if a.PendingAction != nil {
		v := common.ClientApplicationPendingAction(*a.PendingAction)
		value.PendingAction = &v
	}
	if a.InfoRequest != nil {
		fields := make([]common.InfoField, 0, len(a.InfoRequest.RequiredFields))
		for _, v := range a.InfoRequest.RequiredFields {
			fields = append(fields, common.InfoField(v))
		}
		types := make([]common.DocumentType, 0, len(a.InfoRequest.RequiredDocumentTypes))
		for _, v := range a.InfoRequest.RequiredDocumentTypes {
			types = append(types, common.DocumentType(v))
		}
		value.InfoRequest = &common.InfoRequest{Id: a.InfoRequest.ID, Message: a.InfoRequest.Message, CreatedAt: a.InfoRequest.CreatedAt, RequiredFields: fields, RequiredDocumentTypes: types, Requirements: profile.RequirementsHTTP(a.InfoRequest.Requirements)}
	}
	return value
}

func (r *Repository) freshness(s *state) {
	a := s.workspace.Assistance
	if rec := s.workspace.Recommendation; rec != nil && rec.Status == statusAwaitingClient {
		if a.ClosedAt != nil || s.grant == nil || s.grant.GrantId != rec.GrantId {
			rec.Status = statusCancelled
		} else if rec.Input.NeedVersion != s.workspace.Need.NeedVersion || rec.Input.ProfileVersion != s.workspace.ProfileVersion || !optionsCurrent(rec.Input.Options, s.workspace.Products) {
			rec.Status = statusStale
		}
	}
	if p := s.workspace.ChangeSet; p != nil && p.Status == statusAwaitingClient {
		if a.ClosedAt != nil || s.grant == nil || s.grant.GrantId != p.GrantId {
			p.Status = statusCancelled
		} else if s.workspace.Application == nil || p.Input.BaseApplicationVersion != s.workspace.Application.Version || p.Input.Context == contextInfoResponse && (s.workspace.Application.InfoRequest == nil || p.Input.RequestId == nil || *p.Input.RequestId != s.workspace.Application.InfoRequest.Id) {
			p.Status = statusStale
		}
	}
}

func optionsCurrent(options []flow.ProductChoice, products []common.Product) bool {
	for _, option := range options {
		if !slices.ContainsFunc(products, func(p common.Product) bool { return p.Id == option.ProductId && p.Version == option.ProductVersion }) {
			return false
		}
	}
	return true
}

func (r *Repository) updateNeed(ctx context.Context, tx pgx.Tx, c model.WorkflowCommand, s *state) error {
	if c.Agent || c.Need == nil || c.Version != s.workspace.Need.NeedVersion {
		return domain.ErrAssistanceVersion
	}
	in := c.Need
	if _, err := tx.Exec(ctx, `UPDATE credit_needs SET version=version+1,purpose=$2,purpose_description=$3,requested_amount_kopecks=$4,requested_term_months=$5,max_payment_kopecks=$6,minimum_useful_amount_kopecks=$7 WHERE id=$1`, s.workspace.Need.NeedId, in.Purpose, in.PurposeDescription, in.RequestedAmountKopecks, in.RequestedTermMonths, in.MaxPaymentKopecks, in.MinimumUsefulAmountKopecks); err != nil {
		return err
	}
	s.workspace.Need = api.Need{NeedId: s.workspace.Need.NeedId, NeedVersion: c.Version + 1, Purpose: in.Purpose, PurposeDescription: in.PurposeDescription, RequestedAmountKopecks: in.RequestedAmountKopecks, RequestedTermMonths: in.RequestedTermMonths, MaxPaymentKopecks: in.MaxPaymentKopecks, MinimumUsefulAmountKopecks: in.MinimumUsefulAmountKopecks}
	r.freshness(s)
	return nil
}

func (r *Repository) recommend(ctx context.Context, tx pgx.Tx, c model.WorkflowCommand, s *state) error {
	if !c.Agent || c.Recommendation == nil || s.grant == nil {
		return domain.ErrAssistanceNotFound
	}
	in := *c.Recommendation
	if c.Version != s.workspace.Need.NeedVersion || in.NeedVersion != c.Version || in.ProfileVersion != s.workspace.ProfileVersion || !optionsCurrent(in.Options, s.workspace.Products) {
		return domain.WorkflowStale("STALE_RECOMMENDATION", "Потребность, профиль или каталог изменились.")
	}
	check := *s.workspace.RecommendationCheck
	if err := validateRecommendationPublication(in, check); err != nil {
		return err
	}
	rec := model.WorkflowRecommendation{Recommendation: flow.Recommendation{
		Id: uuid.New(), Version: 1, AssistanceId: c.AssistanceID, AssignmentId: s.grant.AssignmentId,
		GrantId: s.grant.GrantId, AuthorId: c.Actor.UserID, CreatedAt: time.Now().UTC(), Status: statusAwaitingClient, Input: in,
	}}
	if in.Kind == flow.NOMATCH {
		rec.Input.Options = []flow.ProductChoice{}
		rec.NoMatchProducts = &check.Products
	}
	if _, err := tx.Exec(ctx, `UPDATE assistance_recommendations SET snapshot=jsonb_set(snapshot,'{status}','"STALE"') WHERE assistance_id=$1 AND snapshot->>'status'='AWAITING_CLIENT'`, c.AssistanceID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO assistance_recommendations(id,assistance_id,snapshot) VALUES($1,$2,$3)`, rec.Id, c.AssistanceID, rec); err != nil {
		return err
	}
	s.workspace.Recommendation = &rec
	return nil
}

func (r *Repository) reviewRecommendation(ctx context.Context, tx pgx.Tx, c model.WorkflowCommand, s *state) error {
	in := c.RecommendationReview
	rec := s.workspace.Recommendation
	if in == nil || rec == nil || in.RecommendationId != rec.Id || c.Version != rec.Version || in.RecommendationVersion != rec.Version || in.NeedVersion != s.workspace.Need.NeedVersion || rec.Status != statusAwaitingClient || s.grant == nil || s.grant.GrantId != rec.GrantId {
		return domain.WorkflowStale("STALE_RECOMMENDATION", "Рекомендация изменилась или доступ отозван.")
	}
	if in.Reject != nil && *in.Reject {
		rec.Version++
		rec.Status = statusRejected
		rec.Comment = in.Comment
		return saveRecommendation(ctx, tx, *rec)
	}
	if rec.Input.Kind != flow.PRODUCTS || in.ProductId == nil || !slices.ContainsFunc(rec.Input.Options, func(o flow.ProductChoice) bool { return o.ProductId == *in.ProductId }) {
		return domain.WorkflowInvalid("INVALID_PRODUCT_CHOICE", "Выберите продукт из рекомендации.")
	}
	var product common.Product
	for _, p := range s.workspace.Products {
		if p.Id == *in.ProductId {
			product = p
		}
	}
	if err := compatibleNeed(s.workspace.Need, product); err != nil {
		return err
	}
	target, err := r.confirmProduct(ctx, tx, c, s, in, product)
	if err != nil {
		return err
	}
	rec.Version++
	rec.Status = statusAccepted
	rec.ApplicationId = target
	if err := saveRecommendation(ctx, tx, *rec); err != nil {
		return err
	}
	return assistance.PublishMilestone(ctx, tx, s.workspace.Assistance, *s.grant, *target, "RECOMMENDATION_ACCEPTED", rec.Id, c.Key, &c.Actor.UserID)
}

func (r *Repository) confirmProduct(ctx context.Context, tx pgx.Tx, c model.WorkflowCommand, s *state, in *flow.RecommendationReview, product common.Product) (*uuid.UUID, error) {
	org := s.workspace.Assistance.OrgId
	repo := apprepo.New(apprepo.Adapt(tx), r.store)
	target := s.workspace.Assistance.Scope.ApplicationId
	if target != nil && s.application.ProductID == *in.ProductId && s.application.ProductVersion == product.Version {
		if s.application.Status != statusDraft || s.application.PendingAction != nil {
			return nil, domain.ErrAssistanceDraft
		}
	} else {
		if target != nil && (in.MoveAssistance == nil || !*in.MoveAssistance || s.application.Status != statusDraft) {
			return nil, domain.WorkflowStale("MOVE_CONFIRMATION_REQUIRED", "Подтвердите создание нового черновика и перенос сопровождения. Исходный черновик сохранится.")
		}
		created, err := repo.Create(ctx, model.CreateApplicationParams{ActorType: workflowActorType(c), OrgID: org, UserID: c.Actor.UserID, ProductID: *in.ProductId, IdempotencyID: c.Key})
		if err != nil {
			return nil, err
		}
		n := s.workspace.Need
		patch := model.ApplicationPatch{AmountKopecks: n.RequestedAmountKopecks, AmountCurrency: currencyRUB, TermMonths: n.RequestedTermMonths, PurposeDescription: n.PurposeDescription}
		if n.Purpose != nil {
			v := string(*n.Purpose)
			patch.Purpose = &v
		}
		if err := domain.ValidateApplicationPatch(patch); err != nil {
			return nil, err
		}
		updated, err := repo.Update(ctx, model.UpdateApplicationParams{OrgID: org, ApplicationID: created.ID, ExpectedVersion: created.Version, Patch: patch})
		if err != nil {
			return nil, err
		}
		if target != nil {
			if _, err := tx.Exec(ctx, `UPDATE applications SET source_application_id=$2 WHERE id=$1`, created.ID, *target); err != nil {
				return nil, err
			}
		}
		// Keep original objects when a need becomes an application. Requirements
		// are checked against the chosen product when building the package.
		if _, err := tx.Exec(ctx, `WITH removed AS (DELETE FROM assistance_prepared_documents WHERE assistance_id=$1 AND applied_at IS NULL AND request_id IS NULL RETURNING storage_bucket,storage_key) UPDATE document_objects o SET delete_requested_at=now() FROM removed d WHERE o.bucket=d.storage_bucket AND o.object_key=d.storage_key`, c.AssistanceID); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE assistance_prepared_documents SET application_id=$2 WHERE assistance_id=$1 AND applied_at IS NULL`, c.AssistanceID, created.ID); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE document_objects o SET application_id=$2 FROM assistance_prepared_documents d WHERE d.assistance_id=$1 AND d.applied_at IS NULL AND o.bucket=d.storage_bucket AND o.object_key=d.storage_key`, c.AssistanceID, created.ID); err != nil {
			return nil, err
		}
		target = &created.ID
		s.application = updated
		a := &s.workspace.Assistance
		a.Scope.ApplicationId = target
		a.RequestVersion++
		if _, err := tx.Exec(ctx, `UPDATE client_assistances SET application_id=$2,request_version=$3 WHERE id=$1`, a.AssistanceId, *target, a.RequestVersion); err != nil {
			return nil, err
		}
		s.grant.Scope.ApplicationId = target
		s.grant.GrantVersion++
		if _, err := tx.Exec(ctx, `UPDATE client_assistance_grants SET application_id=$2,version=$3 WHERE id=$1`, s.grant.GrantId, *target, s.grant.GrantVersion); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE credit_needs SET product_id=$2 WHERE id=$1`, s.workspace.Need.NeedId, *in.ProductId); err != nil {
			return nil, err
		}
		if err := assistance.PublishWorkflow(ctx, tx, *a, c.Key, s.grant); err != nil {
			return nil, err
		}
		public := applicationPublic(updated)
		s.workspace.Application = &public
	}

	return target, nil
}

func saveRecommendation(ctx context.Context, tx pgx.Tx, rec model.WorkflowRecommendation) error {
	_, err := tx.Exec(ctx, `UPDATE assistance_recommendations SET snapshot=$2 WHERE id=$1`, rec.Id, rec)
	return err
}

func toPatch(in *common.ApplicationFormPatch) model.ApplicationPatch {
	if in == nil {
		return model.ApplicationPatch{}
	}
	p := model.ApplicationPatch{TermMonths: in.TermMonths, PurposeDescription: in.PurposeDescription, CreditRequest: in.CreditRequest}
	if in.Amount != nil {
		p.AmountKopecks = &in.Amount.AmountKopecks
		p.AmountCurrency = string(in.Amount.Currency)
	}
	if in.Purpose != nil {
		v := string(*in.Purpose)
		p.Purpose = &v
	}
	if in.Company != nil {
		v := profile.FromHTTP(*in.Company)
		p.Company = &v
	}
	return p
}

func (r *Repository) preparePackage(ctx context.Context, tx pgx.Tx, c model.WorkflowCommand, s *state) error {
	in := c.Package
	a := s.workspace.Application
	if !c.Agent || s.grant == nil || in == nil || a == nil {
		return domain.ErrAssistanceNotFound
	}
	if len(c.DocumentBindings) > 100 {
		return domain.ErrInvalidDocumentUpload
	}
	if c.Version != a.Version || in.BaseApplicationVersion != a.Version || a.PendingAction != nil {
		return domain.WorkflowStale("STALE_CHANGE_SET", "Заявка изменилась. Просмотрите её заново.")
	}
	if !packageMatchesStage(in, a) {
		return domain.WorkflowStale("STALE_CHANGE_SET", "Пакет не соответствует текущему этапу заявки.")
	}
	patch := toPatch(in.Patch)
	if !emptyPatch(patch) {
		if err := domain.ValidateApplicationPatch(patch); err != nil {
			return err
		}
	} else if len(in.DocumentIds) == 0 {
		return domain.ErrInvalidApplicationPatch
	}
	if in.Patch != nil && in.Patch.Company != nil && !profile.ValidCurrencies(*in.Patch.Company) {
		return domain.ErrInvalidCompanyProfile
	}
	if err := checkPackagePrivacy(ctx, tx, c); err != nil {
		return err
	}
	for _, id := range in.DocumentIds {
		if err := checkDocumentPrivacy(ctx, tx, c, id); err != nil {
			return err
		}
	}
	docs, err := r.packageDocuments(ctx, tx, s, in.DocumentIds)
	if err != nil {
		return err
	}
	if err := validatePackageDocuments(ctx, tx, c, s, docs); err != nil {
		return err
	}
	p := flow.ChangeSet{Id: uuid.New(), Version: 1, AssistanceId: c.AssistanceID, ApplicationId: a.Id, AssignmentId: s.grant.AssignmentId, GrantId: s.grant.GrantId, AuthorId: c.Actor.UserID, CreatedAt: time.Now().UTC(), Status: statusAwaitingClient, Input: *in, Before: *a, Documents: docs}
	if _, err := tx.Exec(ctx, `UPDATE assistance_change_sets SET snapshot=jsonb_set(snapshot,'{status}','"STALE"') WHERE assistance_id=$1 AND snapshot->>'status'='AWAITING_CLIENT'`, c.AssistanceID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO assistance_change_sets(id,assistance_id,application_id,snapshot) VALUES($1,$2,$3,$4)`, p.Id, c.AssistanceID, a.Id, p); err != nil {
		return err
	}
	s.workspace.ChangeSet = &p
	return nil
}

func (r *Repository) packageDocuments(ctx context.Context, tx pgx.Tx, s *state, ids []uuid.UUID) ([]common.DocumentMetadata, error) {
	docs := []common.DocumentMetadata{}
	seen := map[uuid.UUID]bool{}
	if len(ids) > 100 {
		return nil, domain.ErrInvalidDocumentUpload
	}
	for _, id := range ids {
		if seen[id] {
			return nil, domain.ErrInvalidDocumentUpload
		}
		seen[id] = true
		var d common.DocumentMetadata
		err := tx.QueryRow(ctx, `SELECT metadata FROM assistance_prepared_documents WHERE id=$1 AND assistance_id=$2 AND grant_id=$3 AND application_id=$4 AND applied_at IS NULL AND expires_at>now() FOR UPDATE`, id, s.workspace.Assistance.AssistanceId, s.grant.GrantId, s.workspace.Application.Id).Scan(&d)
		if errors.Is(err, pgx.ErrNoRows) {
			index := slices.IndexFunc(s.workspace.Application.Documents, func(d common.DocumentMetadata) bool { return d.Id == id })
			if index < 0 {
				return nil, domain.ErrDocumentNotFound
			}
			d = s.workspace.Application.Documents[index]
		} else if err != nil {
			return nil, err
		}
		docs = append(docs, d)
	}
	return docs, nil
}

func (r *Repository) attachDocuments(ctx context.Context, tx pgx.Tx, s *state, p flow.ChangeSet) error {
	for _, d := range p.Documents {
		if err := validateRequestedDocumentForPackage(ctx, tx, s, d, p.Input.RequestId); err != nil {
			return err
		}
		var bucket, key string
		err := tx.QueryRow(ctx, `SELECT storage_bucket,storage_key FROM assistance_prepared_documents WHERE id=$1 AND assistance_id=$2 AND grant_id=$3 AND application_id=$4 AND applied_at IS NULL AND expires_at>now() FOR UPDATE`, d.Id, p.AssistanceId, s.grant.GrantId, p.ApplicationId).Scan(&bucket, &key)
		if errors.Is(err, pgx.ErrNoRows) {
			if slices.ContainsFunc(s.workspace.Application.Documents, func(existing common.DocumentMetadata) bool { return existing.Id == d.Id && existing.Sha256 == d.Sha256 }) {
				continue
			}
			return domain.ErrDocumentNotFound
		}
		if err != nil {
			return err
		}
		var from, to *time.Time
		if d.CoveragePeriod != nil {
			from = &d.CoveragePeriod.From.Time
			to = &d.CoveragePeriod.To.Time
		}
		_, err = tx.Exec(ctx, `INSERT INTO application_documents(id,application_id,document_type,file_name,storage_key,size_bytes,sha256,is_mock,uploaded_by,requirement_id,coverage_from,coverage_to,storage_bucket,content_type) VALUES($1,$2,$3,$4,$5,$6,$7,true,COALESCE((SELECT uploaded_by FROM assistance_prepared_documents WHERE id=$1),$8),$9,$10,$11,$12,$13) ON CONFLICT(id) DO NOTHING`, d.Id, p.ApplicationId, d.DocumentType, d.FileName, key, d.SizeBytes, d.Sha256, p.AuthorId, d.RequirementId, from, to, bucket, d.ContentType)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE assistance_prepared_documents SET applied_at=now() WHERE id=$1`, d.Id); err != nil {
			return err
		}
		if err := documentjobs.Enqueue(ctx, tx, d.Id, r.analysisMode); err != nil {
			return err
		}
	}
	return nil
}

func (r *Repository) reviewPackage(ctx context.Context, tx pgx.Tx, c model.WorkflowCommand, s *state) error {
	in := c.PackageReview
	p, err := validateReview(c, s)
	if err != nil {
		return err
	}
	a := s.workspace.Application
	if in.Action == "REJECT" {
		if p.Status != statusAwaitingClient {
			return domain.WorkflowStale("STALE_CHANGE_SET", "Пакет уже применён.")
		}
		p.Version++
		p.Status = statusRejected
		p.Comment = in.Comment
		return savePackage(ctx, tx, *p)
	}
	if c.Agent {
		scopeCommand := c
		scopeCommand.Package = &p.Input
		if err := checkPackagePrivacy(ctx, tx, scopeCommand); err != nil {
			return err
		}
		for _, d := range p.Documents {
			if err := checkDocumentPrivacy(ctx, tx, c, d.Id); err != nil {
				return err
			}
		}
	}
	if err := validateReviewAction(in, p, a); err != nil {
		return err
	}
	if err := r.performPackage(ctx, tx, c, s, p, in.Action); err != nil {
		return err
	}
	updated, err := apprepo.New(apprepo.Adapt(tx), r.store).Get(ctx, s.workspace.Assistance.OrgId, p.ApplicationId)
	if err != nil {
		return err
	}
	s.application = updated
	public := applicationPublic(s.application)
	s.workspace.Application = &public
	p.Version++
	p.AppliedApplicationVersion = &s.application.Version
	p.Status = statusApplied
	action := flow.ChangeSetAppliedAction(in.Action)
	p.AppliedAction = &action
	if err := savePackage(ctx, tx, *p); err != nil {
		return err
	}
	return assistance.PublishMilestone(ctx, tx, s.workspace.Assistance, *s.grant, p.ApplicationId, "PACKAGE_APPLIED", p.Id, c.Key, &c.Actor.UserID)
}

func validateReview(c model.WorkflowCommand, s *state) (*flow.ChangeSet, error) {
	in := c.PackageReview
	p := s.workspace.ChangeSet
	a := s.workspace.Application
	if in == nil || p == nil || a == nil || s.grant == nil || s.grant.GrantId != p.GrantId || p.ApplicationId != a.Id || in.ChangeSetId != p.Id || in.ChangeSetVersion != p.Version || c.Version != p.Version || in.ApplicationVersion != a.Version {
		return nil, domain.WorkflowStale("STALE_CHANGE_SET", "Пакет или заявка изменились. Просмотрите изменения заново.")
	}
	if p.Status != statusAwaitingClient && p.Status != statusApplied {
		return nil, domain.WorkflowStale("STALE_CHANGE_SET", "Пакет недоступен для подтверждения.")
	}
	return p, nil
}

func validateReviewAction(in *flow.PackageReview, p *flow.ChangeSet, a *common.ClientApplication) error {
	if in.Action != "APPLY" && in.Action != actionSubmit && in.Action != actionAnswer {
		return domain.WorkflowInvalid("INVALID_PACKAGE_ACTION", "Выберите действие с пакетом.")
	}
	if p.Input.Context == contextSubmission && in.Action == actionAnswer || p.Input.Context == contextInfoResponse && in.Action == actionSubmit {
		return domain.WorkflowInvalid("INVALID_PACKAGE_ACTION", "Действие не соответствует назначению пакета.")
	}
	if p.Status == statusApplied && (p.AppliedApplicationVersion == nil || *p.AppliedApplicationVersion != a.Version) {
		return domain.WorkflowStale("STALE_CHANGE_SET", "После подтверждения пакета заявка изменилась.")
	}
	if p.Status == statusApplied && (p.AppliedAction == nil || *p.AppliedAction != "APPLY") {
		return domain.WorkflowStale("STALE_CHANGE_SET", "Отправка пакета уже подтверждена.")
	}
	return nil
}

func (r *Repository) performPackage(ctx context.Context, tx pgx.Tx, c model.WorkflowCommand, s *state, p *flow.ChangeSet, action flow.PackageReviewAction) error {
	a := s.workspace.Application
	repo := apprepo.New(apprepo.Adapt(tx), r.store)
	org := s.workspace.Assistance.OrgId
	if p.Status == statusAwaitingClient {
		if p.Input.BaseApplicationVersion != a.Version {
			return domain.WorkflowStale("STALE_CHANGE_SET", "Изменилась просмотренная версия заявки.")
		}
		if err := r.attachDocuments(ctx, tx, s, *p); err != nil {
			return err
		}
		if p.Input.Context == contextSubmission {
			patch := toPatch(p.Input.Patch)
			if emptyPatch(patch) {
				if _, err := tx.Exec(ctx, `UPDATE applications SET version=version+1,updated_at=greatest(now(),updated_at) WHERE id=$1`, a.Id); err != nil {
					return err
				}
				s.application.Version++
			} else {
				if err := domain.ValidateApplicationPatch(patch); err != nil {
					return err
				}
				updated, err := repo.Update(ctx, model.UpdateApplicationParams{OrgID: org, ApplicationID: a.Id, ExpectedVersion: a.Version, Patch: patch})
				if err != nil {
					return err
				}
				s.application = updated
			}
		} else {
			if a.InfoRequest == nil || p.Input.RequestId == nil || a.InfoRequest.Id != *p.Input.RequestId {
				return domain.ErrStaleInfoRequest
			}
			if _, err := tx.Exec(ctx, `UPDATE applications SET version=version+1,updated_at=greatest(now(),updated_at) WHERE id=$1`, a.Id); err != nil {
				return err
			}
			s.application.Version++
		}
	}
	approved := *p
	approved.Status = statusApplied
	if err := assistance.PublishMilestone(ctx, tx, s.workspace.Assistance, *s.grant, p.ApplicationId, "PACKAGE_APPLIED", p.Id, c.Key, &c.Actor.UserID); err != nil {
		return err
	}
	if err := savePackage(ctx, tx, approved); err != nil {
		return err
	}
	if action == actionSubmit {
		submitted, err := repo.Submit(ctx, model.SubmitApplicationParams{ActorType: workflowActorType(c), ConfirmedChangeSetID: &p.Id, OrgID: org, UserID: c.Actor.UserID, ApplicationID: a.Id, IdempotencyID: c.Key})
		if err != nil {
			return err
		}
		s.application = submitted
	}
	if action == actionAnswer {
		if a.InfoRequest == nil || p.Input.RequestId == nil || a.InfoRequest.Id != *p.Input.RequestId {
			return domain.ErrStaleInfoRequest
		}
		patch := toPatch(p.Input.Patch)
		raw, _ := json.Marshal(p.Input)
		hash := sha256.Sum256(raw)
		ids := []uuid.UUID{}
		for _, d := range p.Documents {
			ids = append(ids, d.Id)
		}
		_, err := repo.ProvideInfo(ctx, model.ProvideInfoParams{ActorType: workflowActorType(c), ConfirmedChangeSetID: &p.Id, OrgID: org, UserID: c.Actor.UserID, ApplicationID: a.Id, RequestID: *p.Input.RequestId, IdempotencyID: c.Key, Company: patch.Company, Fields: optionalPatch(patch), DocumentIDs: ids, DocumentsSpecified: true, RequestHash: hash[:]})
		if err != nil {
			return err
		}
		updated, err := repo.Get(ctx, org, a.Id)
		if err != nil {
			return err
		}
		s.application = updated
	}

	return nil
}

func savePackage(ctx context.Context, tx pgx.Tx, p flow.ChangeSet) error {
	_, err := tx.Exec(ctx, `UPDATE assistance_change_sets SET snapshot=$2 WHERE id=$1`, p.Id, p)
	return err
}

func emptyPatch(p model.ApplicationPatch) bool {
	return p.AmountKopecks == nil && p.TermMonths == nil && p.Purpose == nil && p.PurposeDescription == nil && p.Company == nil && p.CreditRequest == nil
}

func optionalPatch(p model.ApplicationPatch) *model.ApplicationPatch {
	if emptyPatch(p) {
		return nil
	}
	return &p
}

func validatePackageDocuments(ctx context.Context, tx pgx.Tx, c model.WorkflowCommand, s *state, docs []common.DocumentMetadata) error {
	for _, binding := range c.DocumentBindings {
		var staged bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM assistance_prepared_documents WHERE id=$1 AND assistance_id=$2 AND grant_id=$3 AND application_id=$4 AND request_id IS NOT NULL AND applied_at IS NULL AND expires_at>now())`, binding.DocumentID, c.AssistanceID, s.grant.GrantId, s.workspace.Application.Id).Scan(&staged); err != nil {
			return err
		}
		if !staged {
			return domain.ErrDocumentNotFound
		}
	}
	if err := bindPackageDocuments(docs, c.DocumentBindings); err != nil {
		return err
	}
	for _, d := range docs {
		if err := validateRequestedDocumentForPackage(ctx, tx, s, d, c.Package.RequestId); err != nil {
			return err
		}
	}
	return nil
}

func workflowActorType(c model.WorkflowCommand) string {
	if c.Agent {
		return "AGENT"
	}
	return "CLIENT"
}

func authorizeWorkflowReview(ctx context.Context, tx pgx.Tx, c model.WorkflowCommand, s state) error {
	// SUBMIT permission is checked before even reserving the action key.
	if c.PackageReview != nil && c.PackageReview.Action == actionSubmit && !c.Actor.CanSubmit && !c.Agent {
		return &domain.WorkflowError{Code: "SUBMIT_NOT_ALLOWED", Kind: kindForbidden, Detail: "Нет права отправить заявку в банк."}
	}
	if c.Agent && (c.Action == "package-review" || c.Action == "recommendation-review") {
		if err := origination.LockAssistanceRepresentation(ctx, tx, s.workspace.Assistance.OrgId, c.AssistanceID, c.PartnerID); err != nil {
			return &domain.WorkflowError{Code: "DOCUMENTED_AUTHORITY_REQUIRED", Kind: kindForbidden, Detail: "Нужно действующее документальное основание представительства."}
		}
	}

	return nil
}

func packageMatchesStage(in *flow.PackageInput, a *common.ClientApplication) bool {
	switch in.Context {
	case contextSubmission:
		return a.Status == statusDraft
	case contextInfoResponse:
		return a.Status == statusNeedsInfo && a.InfoRequest != nil && in.RequestId != nil && *in.RequestId == a.InfoRequest.Id
	default:
		return false
	}
}
