package workflow

import (
	"context"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	document "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/document"
)

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -out mocks_test.go . Repository

type Repository interface {
	StageDocument(context.Context, model.WorkflowCommand, model.AddApplicationDocumentParams) (common.DocumentMetadata, error)
	ReadDocument(context.Context, model.WorkflowCommand, uuid.UUID) (model.DocumentContent, error)
	Execute(context.Context, model.WorkflowCommand) (model.WorkflowWorkspace, error)
}
type Usecase struct{ repository Repository }

func New(repository Repository) *Usecase { return &Usecase{repository: repository} }
func (u *Usecase) Execute(ctx context.Context, c model.WorkflowCommand) (model.WorkflowWorkspace, error) {
	if c.AssistanceID == uuid.Nil || c.Actor.UserID == uuid.Nil || c.Agent && (c.AssignmentID == uuid.Nil || c.GrantID == uuid.Nil) {
		return model.WorkflowWorkspace{}, domain.ErrAssistanceNotFound
	}
	if n := c.Need; n != nil {
		for _, amount := range []*int64{n.RequestedAmountKopecks, n.MaxPaymentKopecks, n.MinimumUsefulAmountKopecks} {
			if amount != nil && (*amount <= 0 || *amount > 9007199254740991) {
				return model.WorkflowWorkspace{}, domain.ErrInvalidNeed
			}
		}
		if n.RequestedTermMonths != nil && (*n.RequestedTermMonths <= 0 || *n.RequestedTermMonths > 2147483647) {
			return model.WorkflowWorkspace{}, domain.ErrInvalidNeed
		}
		if n.PurposeDescription != nil && utf8.RuneCountInString(*n.PurposeDescription) > 1000 {
			return model.WorkflowWorkspace{}, domain.ErrInvalidNeed
		}
		if n.Purpose != nil && !n.Purpose.Valid() {
			return model.WorkflowWorkspace{}, domain.ErrInvalidNeed
		}
	}
	return u.repository.Execute(ctx, c)
}

func (u *Usecase) StageDocument(ctx context.Context, c model.WorkflowCommand, params model.AddApplicationDocumentParams) (common.DocumentMetadata, error) {
	if c.Key == uuid.Nil || c.AssistanceID == uuid.Nil || c.Actor.UserID == uuid.Nil {
		return common.DocumentMetadata{}, domain.ErrAssistanceNotFound
	}
	if c.Agent {
		if c.AssignmentID == uuid.Nil || c.GrantID == uuid.Nil || c.DocumentRequestID != uuid.Nil || c.DocumentItemID != uuid.Nil {
			return common.DocumentMetadata{}, domain.ErrAssistanceNotFound
		}
	} else if c.Actor.Role != "CLIENT" || c.Actor.OrgID == uuid.Nil || c.DocumentRequestID == uuid.Nil || c.DocumentItemID == uuid.Nil || c.Version <= 0 {
		return common.DocumentMetadata{}, domain.ErrAssistanceNotFound
	}
	if err := document.ValidateContent(params); err != nil {
		return common.DocumentMetadata{}, err
	}
	return u.repository.StageDocument(ctx, c, params)
}

func (u *Usecase) ReadDocument(ctx context.Context, c model.WorkflowCommand, id uuid.UUID) (model.DocumentContent, error) {
	if id == uuid.Nil || c.AssistanceID == uuid.Nil || c.Actor.UserID == uuid.Nil || c.Agent && (c.AssignmentID == uuid.Nil || c.GrantID == uuid.Nil) {
		return model.DocumentContent{}, domain.ErrDocumentNotFound
	}
	return u.repository.ReadDocument(ctx, c, id)
}
