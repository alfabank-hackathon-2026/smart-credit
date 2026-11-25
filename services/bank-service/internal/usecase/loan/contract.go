package loan

import (
	"context"
	"time"

	"github.com/google/uuid"

	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
)

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -out mocks_test.go . Repository TransactionManager

type Repository interface {
	LoadSecurityCase(context.Context, uuid.UUID) (*SecurityCase, error)
	StoreSecurityReview(context.Context, *SecurityCase, domain.Security, uuid.UUID, string) error
	Load(context.Context, uuid.UUID, bool) (*domain.State, error)
	Save(context.Context, *domain.State, string, uuid.UUID, string) error
	List(context.Context) ([]domain.Loan, error)
	Replay(context.Context, uuid.UUID, uuid.UUID, string, uuid.UUID, []byte) ([]byte, int64, error)
	Remember(context.Context, uuid.UUID, uuid.UUID, string, uuid.UUID, []byte, []byte, int64) error
	ProcessEvent(context.Context, uuid.UUID, uuid.UUID, int64, []byte) (bool, error)
	Now(context.Context) (time.Time, error)
}
type TransactionManager interface {
	WithinTransaction(context.Context, func(context.Context) error) error
}
type Decision struct {
	LoanID, RequestID, ActorID, Key uuid.UUID
	Expected                        int64
	Operation, Outcome, Reason      string
}
type Result struct {
	Body    []byte
	Version int64
}
type Command struct {
	EventID, LoanID, OrgID, RequestID uuid.UUID
	CommandVersion, Expected          int64
	Amount                            int64
	Kind, Correlation                 string
	Fingerprint                       []byte
}

type SecurityCase struct {
	ID, OrgID  uuid.UUID
	Version    int64
	Securities []domain.Security
	Documents  map[uuid.UUID]string
	Loan       *domain.State
}
type SecurityReview struct {
	ApplicationID, SecurityID, ActorID, Key uuid.UUID
	Expected                                int64
	Status, Reason                          string
}
