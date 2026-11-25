package expire

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -out mocks_test.go . TransactionManager Queue Assignments Events

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
)

type TransactionManager interface {
	WithinTransaction(context.Context, func(context.Context) error) error
}

type Queue interface {
	LockNextExpiration(context.Context) (*uuid.UUID, error)
}

type Assignments interface {
	LockLive(context.Context, uuid.UUID) ([]domain.Assignment, error)
	Now(context.Context) (time.Time, error)
	SaveExpired(context.Context, domain.Assignment) (time.Time, error)
}

type Events interface {
	AssignmentExpired(context.Context, domain.Assignment, time.Time) error
}
