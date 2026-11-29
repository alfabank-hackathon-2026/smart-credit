package workflow

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	apprepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/application"
)

const (
	statusUploaded  = "UPLOADED"
	statusNeedsInfo = "NEEDS_INFO"
	statusCancelled = "CANCELLED"
	statusAccepted  = "ACCEPTED"
)

func validateDocumentRequest(in *model.DocumentRequestInput) error {
	if in == nil || len(in.Items) == 0 || len(in.Items) > 100 || in.BankRequestID != nil && *in.BankRequestID == uuid.Nil {
		return domain.ErrInvalidDocumentUpload
	}
	for _, item := range in.Items {
		kind, exists := commonpb.DocumentType_value["DOCUMENT_TYPE_"+string(item.DocumentType)]
		if !exists || kind == 0 || strings.TrimSpace(item.Description) == "" || len(item.Description) > 2000 || item.RequirementID != nil && (strings.TrimSpace(*item.RequirementID) == "" || len(*item.RequirementID) > 512) {
			return domain.ErrInvalidDocumentUpload
		}
		if p := item.CoveragePeriod; p != nil && (p.From.IsZero() || p.To.IsZero() || p.From.After(p.To.Time)) {
			return domain.ErrInvalidDocumentUpload
		}
	}
	return nil
}

func (r *Repository) createDocumentRequest(ctx context.Context, tx pgx.Tx, c model.WorkflowCommand, s *state) error {
	if !c.Agent || s.grant == nil {
		return domain.ErrAssistanceNotFound
	}
	if c.Version != s.workspace.Assistance.RequestVersion {
		return domain.ErrAssistanceVersion
	}
	if err := validateDocumentRequest(c.DocumentRequest); err != nil {
		return err
	}
	in := c.DocumentRequest
	if in.BankRequestID != nil {
		a := s.workspace.Application
		if a == nil || a.Status != statusNeedsInfo || a.InfoRequest == nil || a.InfoRequest.Id != *in.BankRequestID {
			return domain.WorkflowStale("STALE_BANK_REQUEST", "Запрос банка изменился.")
		}
	}
	request := model.DocumentRequest{ID: uuid.New(), AssistanceID: c.AssistanceID, GrantID: s.grant.GrantId, Version: 1, CreatedAt: time.Now().UTC(), BankRequestID: in.BankRequestID, Items: []model.DocumentRequirement{}}
	for _, item := range in.Items {
		if err := checkDocumentMetadataPrivacy(ctx, tx, c, common.DocumentMetadata{DocumentType: item.DocumentType, RequirementId: item.RequirementID}); err != nil {
			return err
		}
		if in.BankRequestID != nil {
			params := requirementParams(item)
			params.ApplicationID = s.workspace.Application.Id
			params.OrgID = s.workspace.Assistance.OrgId
			if err := apprepo.ValidateDocumentUpload(ctx, tx, params); err != nil {
				return err
			}
		}
		request.Items = append(request.Items, model.DocumentRequirement{DocumentRequirementInput: item, ID: uuid.New(), Status: "REQUESTED", Documents: []common.DocumentMetadata{}})
	}
	if _, err := tx.Exec(ctx, `INSERT INTO assistance_document_requests(id,assistance_id,snapshot) VALUES($1,$2,$3)`, request.ID, c.AssistanceID, request); err != nil {
		return err
	}
	s.workspace.DocumentRequests = append(s.workspace.DocumentRequests, request)
	return nil
}

func requirementParams(item model.DocumentRequirementInput) model.AddApplicationDocumentParams {
	p := model.AddApplicationDocumentParams{DocumentType: string(item.DocumentType), RequirementID: item.RequirementID}
	if item.CoveragePeriod != nil {
		p.CoverageFrom, p.CoverageTo = &item.CoveragePeriod.From.Time, &item.CoveragePeriod.To.Time
	}
	return p
}

func validateRequestedUpload(item model.DocumentRequirement, p model.AddApplicationDocumentParams) error {
	if string(item.DocumentType) != p.DocumentType || (item.RequirementID == nil) != (p.RequirementID == nil) || item.RequirementID != nil && *item.RequirementID != *p.RequirementID {
		return domain.ErrApplicationDocumentType
	}
	if (p.CoverageFrom == nil) != (p.CoverageTo == nil) || p.CoverageFrom != nil && p.CoverageFrom.After(*p.CoverageTo) {
		return domain.ErrInvalidDocumentUpload
	}
	if period := item.CoveragePeriod; period != nil && (p.CoverageFrom == nil || p.CoverageFrom.After(period.From.Time) || p.CoverageTo.Before(period.To.Time)) {
		return domain.ErrInvalidDocumentUpload
	}
	return nil
}

func loadDocumentRequests(ctx context.Context, tx pgx.Tx, id uuid.UUID, s *state) error {
	s.workspace.DocumentRequests = []model.DocumentRequest{}
	rows, err := tx.Query(ctx, `SELECT snapshot FROM assistance_document_requests WHERE assistance_id=$1 ORDER BY created_at,id`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var request model.DocumentRequest
		if err := rows.Scan(&request); err != nil {
			return err
		}
		for i := range request.Items {
			item := &request.Items[i]
			switch {
			case s.workspace.Assistance.ClosedAt != nil || s.grant == nil || s.grant.GrantId != request.GrantID:
				item.Status = statusCancelled
			case request.BankRequestID != nil && (s.workspace.Application == nil || s.workspace.Application.InfoRequest == nil || s.workspace.Application.InfoRequest.Id != *request.BankRequestID):
				item.Status = "STALE"
			case len(item.Documents) > 0:
				id := item.Documents[len(item.Documents)-1].Id
				present := false
				for _, d := range s.workspace.PreparedDocuments {
					if d.Id == id {
						present = true
					}
				}
				if a := s.workspace.Application; a != nil {
					for _, d := range a.Documents {
						if d.Id == id {
							present = true
						}
					}
				}
				if !present {
					item.Status = "EXPIRED"
				}
			}
		}
		s.workspace.DocumentRequests = append(s.workspace.DocumentRequests, request)
	}
	return rows.Err()
}

func lockDocumentRequirement(ctx context.Context, tx pgx.Tx, c model.WorkflowCommand, s *state, requestID, itemID uuid.UUID) (model.DocumentRequest, int, error) {
	var request model.DocumentRequest
	err := tx.QueryRow(ctx, `SELECT snapshot FROM assistance_document_requests WHERE id=$1 AND assistance_id=$2 FOR UPDATE`, requestID, c.AssistanceID).Scan(&request)
	if errors.Is(err, pgx.ErrNoRows) {
		return request, 0, domain.ErrDocumentNotFound
	}
	if err != nil {
		return request, 0, err
	}
	if s.grant == nil || s.workspace.Assistance.ClosedAt != nil || request.GrantID != s.grant.GrantId {
		return request, 0, domain.ErrAssistanceNotFound
	}
	if request.BankRequestID != nil {
		a := s.workspace.Application
		if a == nil || a.InfoRequest == nil || a.Status != statusNeedsInfo || a.InfoRequest.Id != *request.BankRequestID {
			return request, 0, domain.WorkflowStale("STALE_BANK_REQUEST", "Запрос банка изменился.")
		}
	}
	for i, item := range request.Items {
		if item.ID == itemID {
			return request, i, nil
		}
	}
	return request, 0, domain.ErrDocumentNotFound
}

func saveDocumentRequest(ctx context.Context, tx pgx.Tx, request model.DocumentRequest) error {
	_, err := tx.Exec(ctx, `UPDATE assistance_document_requests SET snapshot=$2 WHERE id=$1`, request.ID, request)
	return err
}

func (r *Repository) reviewRequestedDocument(ctx context.Context, tx pgx.Tx, c model.WorkflowCommand, s *state) error {
	in := c.DocumentReview
	if !c.Agent || in == nil {
		return domain.ErrAssistanceNotFound
	}
	if in.Decision != statusAccepted && in.Decision != statusRejected || len(in.Reason) > 2000 || in.Decision == statusRejected && strings.TrimSpace(in.Reason) == "" {
		return domain.ErrInvalidDocumentUpload
	}
	request, i, err := lockDocumentRequirement(ctx, tx, c, s, in.RequestID, in.ItemID)
	if err != nil {
		return err
	}
	item := &request.Items[i]
	if err := checkDocumentPrivacy(ctx, tx, c, in.DocumentID); err != nil {
		return err
	}
	if c.Version != request.Version || item.Status != statusUploaded || len(item.Documents) == 0 || item.Documents[len(item.Documents)-1].Id != in.DocumentID {
		return domain.ErrAssistanceVersion
	}
	tag, err := tx.Exec(ctx, `UPDATE assistance_prepared_documents SET review_status=$2 WHERE id=$1 AND request_id=$3 AND item_id=$4 AND applied_at IS NULL AND expires_at>now()`, in.DocumentID, in.Decision, request.ID, item.ID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return domain.ErrDocumentNotFound
	}
	item.Status, item.Reason = in.Decision, in.Reason
	request.Version++
	if err := saveDocumentRequest(ctx, tx, request); err != nil {
		return err
	}
	return loadDocumentRequests(ctx, tx, c.AssistanceID, s)
}

func validateRequestedDocumentForPackage(ctx context.Context, tx pgx.Tx, s *state, d common.DocumentMetadata, bankRequestID *uuid.UUID) error {
	var status string
	var request model.DocumentRequest
	err := tx.QueryRow(ctx, `SELECT d.review_status,r.snapshot FROM assistance_prepared_documents d JOIN assistance_document_requests r ON r.id=d.request_id WHERE d.id=$1 AND d.assistance_id=$2`, d.Id, s.workspace.Assistance.AssistanceId).Scan(&status, &request)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if status != statusAccepted {
		return domain.WorkflowStale("DOCUMENT_NOT_ACCEPTED", "Агент должен принять документ перед включением в пакет.")
	}
	if request.BankRequestID != nil && (bankRequestID == nil || *bankRequestID != *request.BankRequestID) {
		return domain.WorkflowStale("STALE_BANK_REQUEST", "Документ собран для другого запроса банка.")
	}
	params := model.AddApplicationDocumentParams{ApplicationID: s.workspace.Application.Id, OrgID: s.workspace.Assistance.OrgId, DocumentType: string(d.DocumentType), RequirementID: d.RequirementId}
	if d.CoveragePeriod != nil {
		params.CoverageFrom, params.CoverageTo = &d.CoveragePeriod.From.Time, &d.CoveragePeriod.To.Time
	}
	return apprepo.ValidateDocumentUpload(ctx, tx, params)
}

func bindPackageDocuments(docs []common.DocumentMetadata, bindings []model.DocumentBinding) error {
	if len(bindings) > 100 {
		return domain.ErrInvalidDocumentUpload
	}
	seen := map[uuid.UUID]bool{}
	for _, binding := range bindings {
		if seen[binding.DocumentID] || strings.TrimSpace(binding.RequirementID) == "" || len(binding.RequirementID) > 512 {
			return domain.ErrInvalidDocumentUpload
		}
		seen[binding.DocumentID] = true
		found := false
		for i := range docs {
			d := &docs[i]
			if d.Id != binding.DocumentID {
				continue
			}
			found = true
			// Applied application metadata cannot be silently rebound by a later
			// package. The caller restricts bindings to staged originals.
			if binding.CoveragePeriod != nil {
				p := binding.CoveragePeriod
				if p.From.IsZero() || p.To.IsZero() || p.From.After(p.To.Time) {
					return domain.ErrInvalidDocumentUpload
				}
				if original := d.CoveragePeriod; original != nil && (p.From.Before(original.From.Time) || p.To.After(original.To.Time)) {
					return domain.ErrInvalidDocumentUpload
				}
				d.CoveragePeriod = p
			}
			requirement := binding.RequirementID
			d.RequirementId = &requirement
		}
		if !found {
			return domain.ErrDocumentNotFound
		}
	}
	return nil
}
