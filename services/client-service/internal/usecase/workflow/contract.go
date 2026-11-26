package workflow

import (
	"context"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	flow "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/workflow"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	document "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/document"
)

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -out mocks_test.go . Repository

type Repository interface {
	StageDocument(context.Context, model.WorkflowCommand, model.AddApplicationDocumentParams) (common.DocumentMetadata, error)
	ReadDocument(context.Context, model.WorkflowCommand, uuid.UUID) (model.DocumentContent, error)
	Execute(context.Context, model.WorkflowCommand) (flow.Workspace, error)
}
type Usecase struct{ repository Repository }

func New(repository Repository) *Usecase { return &Usecase{repository: repository} }
func (u *Usecase) Execute(ctx context.Context, c model.WorkflowCommand) (flow.Workspace, error) {
	if c.AssistanceID == uuid.Nil || c.Actor.UserID == uuid.Nil || c.Agent && (c.AssignmentID == uuid.Nil || c.GrantID == uuid.Nil) {
		return flow.Workspace{}, domain.ErrAssistanceNotFound
	}
	if n := c.Need; n != nil {
		for _, amount := range []*int64{n.RequestedAmountKopecks, n.MaxPaymentKopecks, n.MinimumUsefulAmountKopecks} {
			if amount != nil && (*amount <= 0 || *amount > 9007199254740991) {
				return flow.Workspace{}, domain.ErrInvalidNeed
			}
		}
		if n.RequestedTermMonths != nil && (*n.RequestedTermMonths <= 0 || *n.RequestedTermMonths > 2147483647) {
			return flow.Workspace{}, domain.ErrInvalidNeed
		}
		if n.PurposeDescription != nil && utf8.RuneCountInString(*n.PurposeDescription) > 1000 {
			return flow.Workspace{}, domain.ErrInvalidNeed
		}
		if n.Purpose != nil && !n.Purpose.Valid() {
			return flow.Workspace{}, domain.ErrInvalidNeed
		}
	}
	return u.repository.Execute(ctx, c)
}

func (u *Usecase) StageDocument(ctx context.Context, c model.WorkflowCommand, params model.AddApplicationDocumentParams) (common.DocumentMetadata, error) {
	if !c.Agent || c.Key == uuid.Nil || c.AssistanceID == uuid.Nil || c.Actor.UserID == uuid.Nil || c.AssignmentID == uuid.Nil || c.GrantID == uuid.Nil {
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
