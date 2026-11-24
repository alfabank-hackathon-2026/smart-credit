package get

import (
	"context"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/model"
)

type repositoryMock struct {
	getCase func(context.Context, uuid.UUID) (model.Case, bool, error)
}

func (m repositoryMock) GetCase(
	ctx context.Context,
	caseID uuid.UUID,
) (model.Case, bool, error) {
	return m.getCase(ctx, caseID)
}
