package loan

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
)

func TestAuthorizedReplayPrecedesVersionCheck(t *testing.T) {
	ctx := context.Background()
	id, request, org := uuid.New(), uuid.New(), uuid.New()
	r := &RepositoryMock{LoadFunc: func(context.Context, uuid.UUID, bool) (*domain.State, error) {
		return &domain.State{Loan: domain.Loan{ID: id, OrgID: org, Version: 99}, Tranches: []domain.Request{{ID: request}}}, nil
	}, ReplayFunc: func(context.Context, uuid.UUID, uuid.UUID, string, uuid.UUID, []byte) ([]byte, int64, error) {
		return []byte(`{"status":"DISBURSED"}`), 2, nil
	}}
	tx := &TransactionManagerMock{WithinTransactionFunc: func(ctx context.Context, f func(context.Context) error) error { return f(ctx) }}
	u := New(r, tx)
	in := Decision{LoanID: id, RequestID: request, ActorID: uuid.New(), Key: uuid.New(), Expected: 1, Operation: "TRANCHE", Outcome: "APPROVE"}
	got, e := u.Decide(ctx, in)
	if e != nil || got.Version != 2 || len(r.SaveCalls()) != 0 {
		t.Fatal(got, e)
	}
	in.ActorID = uuid.Nil
	if _, e = u.Decide(ctx, in); e == nil || len(r.LoadCalls()) != 1 {
		t.Fatal("authorization bypassed on replay", e)
	}
}

func TestSaveFailurePropagatesAndDoesNotRemember(t *testing.T) {
	now := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	s, e := domain.New(uuid.New(), uuid.New(), "Borrower", 365000, 12, 0, domain.SingleTerms(), now)
	if e != nil {
		t.Fatal(e)
	}
	failure := errors.New("outbox unavailable")
	r := &RepositoryMock{LoadFunc: func(context.Context, uuid.UUID, bool) (*domain.State, error) { return s, nil }, ReplayFunc: func(context.Context, uuid.UUID, uuid.UUID, string, uuid.UUID, []byte) ([]byte, int64, error) {
		return nil, 0, nil
	}, NowFunc: func(context.Context) (time.Time, error) { return now, nil }, SaveFunc: func(context.Context, *domain.State, string, uuid.UUID, string) error { return failure }}
	tx := &TransactionManagerMock{WithinTransactionFunc: func(ctx context.Context, f func(context.Context) error) error { return f(ctx) }}
	_, e = New(r, tx).Decide(context.Background(), Decision{LoanID: s.Loan.ID, RequestID: s.Tranches[0].ID, ActorID: uuid.New(), Key: uuid.New(), Expected: 1, Operation: "TRANCHE", Outcome: "APPROVE"})
	if !errors.Is(e, failure) || len(r.RememberCalls()) != 0 {
		t.Fatal(e)
	}
}
