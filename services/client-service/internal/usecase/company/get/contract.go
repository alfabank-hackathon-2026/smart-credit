package get

import (
	"context"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

type Repository interface {
	Fetch(context.Context, uuid.UUID) (model.Company, error)
}
