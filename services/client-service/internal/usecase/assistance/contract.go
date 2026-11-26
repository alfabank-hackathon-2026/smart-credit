package assistance

import (
	"context"

	"github.com/google/uuid"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

type Store interface {
	CreateNeed(context.Context, model.AssistanceCommand, api.CreateNeed) (api.Need, error)
	Request(context.Context, model.AssistanceCommand, model.AssistanceRequest) (api.Assistance, error)
	Get(context.Context, uuid.UUID, uuid.UUID) (api.Assistance, error)
	List(ctx context.Context, org uuid.UUID, application, after *uuid.UUID, limit int) ([]api.Assistance, error)
	Cancel(context.Context, model.AssistanceCommand, uuid.UUID, int64) (api.Assistance, error)
}
