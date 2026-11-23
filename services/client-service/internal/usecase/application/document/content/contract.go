package content

import (
	"context"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

type Repository interface {
	GetDocumentContent(context.Context, model.GetDocumentContentParams) (model.DocumentContent, error)
}

type Usecase struct{ repository Repository }

func New(repository Repository) *Usecase { return &Usecase{repository: repository} }

func (u *Usecase) Execute(ctx context.Context, params model.GetDocumentContentParams) (model.DocumentContent, error) {
	if params.ApplicationID == uuid.Nil || params.DocumentID == uuid.Nil {
		return model.DocumentContent{}, domain.ErrDocumentNotFound
	}
	return u.repository.GetDocumentContent(ctx, params)
}
