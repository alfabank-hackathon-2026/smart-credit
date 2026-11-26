package read

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -out mocks_test.go . Assignments AccessChecker

import (
	"context"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

type Assignments interface {
	List(context.Context, model.AssignmentFilter) ([]domain.Assignment, error)
	Get(context.Context, uuid.UUID, uuid.UUID) (domain.Assignment, error)
}

type AccessChecker interface {
	CheckAccess(context.Context, domain.Assignment) (int64, error)
}

type Input struct {
	AgentID     uuid.UUID
	Status      string
	Cursor      *string
	Limit       *int
	SkipRevoked bool
}
