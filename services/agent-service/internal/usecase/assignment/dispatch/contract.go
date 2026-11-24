package dispatch

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -out mocks_test.go . TransactionManager Queue Agents Assignments Events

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

type Queue interface {
	LockNext(context.Context) (*model.QueuedAssistance, error)
	Postpone(context.Context, uuid.UUID, time.Duration) error
}

type Agents interface {
	LockAvailable(context.Context, uuid.UUID, int) (*model.AgentSlot, error)
}

type Assignments interface {
	LockLive(context.Context, uuid.UUID) ([]domain.Assignment, error)
	SaveOffered(context.Context, domain.Assignment, int) error
}

type Events interface {
	AssignmentOffered(context.Context, domain.Assignment) error
}
