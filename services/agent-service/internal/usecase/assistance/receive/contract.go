package receive

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -out mocks_test.go . TransactionManager ProcessedEvents Requests Assignments Events

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

type TransactionManager interface {
	WithinTransaction(context.Context, func(context.Context) error) error
}

type ProcessedEvents interface {
	Reserve(context.Context, model.AssistanceEvent) (bool, error)
}

type Requests interface {
	Lock(context.Context, uuid.UUID) (*domain.Assistance, error)
	Save(context.Context, domain.Assistance) error
}

type Assignments interface {
	LockOwned(context.Context, uuid.UUID, uuid.UUID) (domain.Assignment, error)
	SaveGrantActivation(context.Context, domain.Assignment) (time.Time, error)
	LockLive(context.Context, uuid.UUID) ([]domain.Assignment, error)
	SaveClosed(context.Context, domain.Assignment) (time.Time, error)
}

type Events interface {
	AssignmentActivationFinished(context.Context, domain.Assignment, time.Time, model.EventMetadata) error
	AssignmentClosed(context.Context, domain.Assignment, time.Time, model.EventMetadata) error
}
