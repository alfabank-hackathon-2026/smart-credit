package respond

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -out mocks_test.go . TransactionManager Requests Assignments Idempotency Events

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

type Requests interface {
	Lock(context.Context, uuid.UUID) (*domain.Assistance, error)
}

type Assignments interface {
	Get(context.Context, uuid.UUID, uuid.UUID) (domain.Assignment, error)
	LockOwned(context.Context, uuid.UUID, uuid.UUID) (domain.Assignment, error)
	Now(context.Context) (time.Time, error)
	SaveResponse(context.Context, domain.Assignment, model.EventMetadata) (time.Time, error)
}

type Idempotency interface {
	Reserve(context.Context, model.AssignmentCommand) (*domain.Assignment, error)
	Complete(context.Context, model.AssignmentCommand, domain.Assignment) error
}

type Events interface {
	AssignmentResponded(context.Context, domain.Assignment, time.Time, model.EventMetadata) error
}
