package submit

import (
	"context"
	"log/slog"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

type UseCase interface {
	Execute(context.Context, model.SubmitApplicationParams) (model.Application, error)
}

type Handler struct {
	usecase UseCase
	logger  *slog.Logger
}

func New(usecase UseCase, logger *slog.Logger) *Handler {
	return &Handler{usecase: usecase, logger: logger.With("component", "handler", "entity", "application")}
}
