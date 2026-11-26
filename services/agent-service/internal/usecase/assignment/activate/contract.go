package activate

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -out mocks_test.go . TransactionManager Jobs Requests Assignments Client Events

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

type Jobs interface {
	Block(context.Context, model.ActivationJob, string) error
	ClaimNext(context.Context, time.Duration) (model.ActivationJob, bool, error)
	Complete(context.Context, model.ActivationJob, string) (bool, error)
	Retry(context.Context, model.ActivationJob, time.Duration, string) error
}

type Requests interface {
	Lock(context.Context, uuid.UUID) (*domain.Assistance, error)
}

type Assignments interface {
	Get(context.Context, uuid.UUID, uuid.UUID) (domain.Assignment, error)
	LockOwned(context.Context, uuid.UUID, uuid.UUID) (domain.Assignment, error)
	SaveActivation(context.Context, domain.Assignment) (time.Time, error)
}

type Client interface {
	Activate(context.Context, model.ActivationJob) (domain.Grant, error)
}

type Events interface {
	AssignmentActivationFinished(context.Context, domain.Assignment, time.Time, model.EventMetadata) error
}
