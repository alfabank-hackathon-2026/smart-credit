package outboxworker

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -out mocks_test.go . Store Publisher

import (
	"context"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

type Store interface {
	ClaimNext(context.Context, time.Duration) (model.OutboxEvent, bool, error)
	MarkPublished(context.Context, model.OutboxEvent) (bool, error)
	Release(context.Context, model.OutboxEvent, time.Duration) error
}

type Publisher interface {
	Publish(context.Context, model.OutboxEvent) error
}
