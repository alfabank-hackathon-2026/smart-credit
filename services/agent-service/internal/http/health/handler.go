package health

import (
	"context"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/generated"
)

type Handler struct {
	db       Pinger
	consumer Readiness
	timeout  time.Duration
}

func New(db Pinger, consumer Readiness, timeout time.Duration) *Handler {
	return &Handler{db: db, consumer: consumer, timeout: timeout}
}

func (h *Handler) Health(context.Context, generated.AgentHealthRequestObject) (generated.AgentHealthResponseObject, error) {
	return generated.AgentHealth204Response{}, nil
}

func (h *Handler) Ready(ctx context.Context, _ generated.AgentReadyRequestObject) (generated.AgentReadyResponseObject, error) {
	ctx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()

	if h.db == nil || h.consumer == nil || h.db.Ping(ctx) != nil || h.consumer.Ready(ctx) != nil {
		return generated.AgentReady503Response{}, nil
	}

	return generated.AgentReady204Response{}, nil
}
