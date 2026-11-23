package timeline

import (
	"context"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

type Repository interface {
	Timeline(context.Context, uuid.UUID, uuid.UUID) ([]model.TimelineEntry, error)
}

type Usecase struct{ repository Repository }

func New(repository Repository) *Usecase { return &Usecase{repository: repository} }

func (u *Usecase) Execute(ctx context.Context, orgID, applicationID uuid.UUID) ([]model.TimelineEntry, error) {
	return u.repository.Timeline(ctx, orgID, applicationID)
}
