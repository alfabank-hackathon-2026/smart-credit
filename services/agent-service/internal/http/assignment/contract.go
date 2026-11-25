package assignment

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -out mocks_test.go . Reader Responder

import (
	"context"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/usecase/assignment/read"
)

type Reader interface {
	List(context.Context, read.Input) (model.AssignmentPage, error)
	Get(context.Context, uuid.UUID, uuid.UUID) (domain.Assignment, error)
}

type Responder interface {
	Execute(context.Context, model.AssignmentCommand) (domain.Assignment, error)
}
