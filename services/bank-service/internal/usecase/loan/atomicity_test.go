package loan

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
)

func atomicityLoan(t *testing.T, amount int64, rate int) *domain.State {
	t.Helper()
	s, err := domain.New(uuid.New(), uuid.New(), "Borrower", amount, 12, rate, domain.SingleTerms(), time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Save captures the state passed to persistence, including catch-up and rejection.
func atomicityUseCase(t *testing.T, s *domain.State, now time.Time) (*UseCase, *RepositoryMock, **domain.State) {
	t.Helper()
	var saved *domain.State
	var remembered []byte
	var version int64
	r := &RepositoryMock{
		LoadFunc: func(_ context.Context, id uuid.UUID, lock bool) (*domain.State, error) {
			if id != s.Loan.ID || !lock {
				t.Fatal("operation must load the loan under its lock")
			}
			return s, nil
		},
		NowFunc: func(context.Context) (time.Time, error) { return now, nil },
		ReplayFunc: func(context.Context, uuid.UUID, uuid.UUID, string, uuid.UUID, []byte) ([]byte, int64, error) {
			return remembered, version, nil
		},
		SaveFunc: func(_ context.Context, state *domain.State, _ string, _ uuid.UUID, _ string) error {
			body, err := json.Marshal(state)
			if err != nil {
				t.Fatal(err)
			}
			saved = new(domain.State)
			if err = json.Unmarshal(body, saved); err != nil {
				t.Fatal(err)
			}
			return nil
		},
		RememberFunc: func(_ context.Context, _, _ uuid.UUID, _ string, _ uuid.UUID, _, body []byte, v int64) error {
			remembered, version = body, v
			return nil
		},
	}
	tx := &TransactionManagerMock{WithinTransactionFunc: func(ctx context.Context, f func(context.Context) error) error { return f(ctx) }}
	return New(r, tx), r, &saved
}

func requireRejectedRequest(t *testing.T, request domain.Request, now time.Time) {
	t.Helper()
	if request.Status != domain.StatusRejected || request.PublicReason == nil || request.ProcessedAt == nil || !request.ProcessedAt.Equal(now) || request.PrincipalApplied != nil || request.InterestApplied != nil {
		t.Fatalf("invalid rejected request: %+v", request)
	}
}

func requireOnlyCatchUpPostings(t *testing.T, got *domain.State, id uuid.UUID, operation string, interest int64, now time.Time) {
	t.Helper()
	wantPostings := 1
	if operation == domain.KindRepayment {
		wantPostings++ // The earlier successful disbursement remains in history.
	}
	if len(got.Transactions) != wantPostings {
		t.Fatalf("unexpected postings: %+v", got.Transactions)
	}
	last := got.Transactions[len(got.Transactions)-1]
	if last.Kind != "INTEREST_ACCRUAL" || last.Interest.Amount != interest || last.Date != domain.Day(now) {
		t.Fatalf("catch-up posting lost: %+v", last)
	}
	for _, p := range got.Transactions {
		if p.RequestID != nil && *p.RequestID == id {
			t.Fatal("rejected request has a financial posting")
		}
	}
}

func TestDecideLateFailurePersistsRejectionWithoutFinancialEffects(t *testing.T) {
	for _, operation := range []string{domain.KindTranche, domain.KindRepayment} {
		t.Run(operation, func(t *testing.T) {
			s := atomicityLoan(t, domain.MaxMoney, 2147483647)
			id, outcome := s.Tranches[0].ID, domain.DecisionApprove
			var principal, interest, total, unbilled int64
			if operation == domain.KindTranche {
				// Exercise an analyst-approved line tranche separately from the SINGLE worker.
				s.Loan.Terms.Mode = domain.ModeLine
				deadline := domain.Day(domain.MonthDate(s.Loan.OpenedAt, 6))
				s.Loan.Terms.Deadline = &deadline
			} else {
				s = atomicityLoan(t, 365000, 1000)
				if err := s.Disburse(s.Tranches[0].ID, s.Loan.OpenedAt); err != nil {
					t.Fatal(err)
				}
				// Catch-up succeeds, but allocation exceeds the actual interest balance.
				s.Schedule[0].Due = domain.Day(s.Loan.OpenedAt)
				s.Schedule[0].PrincipalDue = domain.RUB(1000)
				s.Schedule[0].InterestDue = domain.RUB(200)
				id, outcome = uuid.New(), domain.DecisionConfirm
				if err := s.Request(id, 1200, domain.KindScheduled, s.Loan.Version, s.Loan.OpenedAt); err != nil {
					t.Fatal(err)
				}
				principal, interest, total, unbilled = 365000, 100, 365000, 100
			}
			now := s.Loan.OpenedAt.AddDate(0, 0, 1)
			u, r, saved := atomicityUseCase(t, s, now)
			in := Decision{LoanID: s.Loan.ID, RequestID: id, ActorID: uuid.New(), Key: uuid.New(), Expected: 1, Operation: operation, Outcome: outcome}
			result, err := u.Decide(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			if *saved == nil {
				t.Fatal("rejection was not saved")
			}
			got := *saved
			request := got.Tranches[0]
			if operation == domain.KindRepayment {
				request = got.Repayments[0]
				if got.Schedule[0].PrincipalPaid.Amount != 0 || got.Schedule[0].InterestPaid.Amount != 0 {
					t.Fatal("rejected payment changed paid obligations")
				}
			} else if got.Loan.Available.Amount != domain.MaxMoney || got.Reserved() != 0 {
				t.Fatal("rejection did not release the tranche reservation")
			}
			requireRejectedRequest(t, request, now)
			if got.Loan.Principal.Amount != principal || got.Loan.Interest.Amount != interest || got.Loan.TotalDisbursed.Amount != total || got.Unbilled != unbilled || got.Loan.AsOf != domain.Day(now) || got.Loan.Version != 2 || result.Version != 2 {
				t.Fatalf("failed operation changed balances or lost catch-up: %+v", got)
			}
			requireOnlyCatchUpPostings(t, got, id, operation, interest, now)
			var response domain.Request
			if err = json.Unmarshal(result.Body, &response); err != nil || response.Status != domain.StatusRejected {
				t.Fatalf("wrong response: %s, %v", result.Body, err)
			}
			replay, err := u.Decide(context.Background(), in)
			if err != nil || string(replay.Body) != string(result.Body) || replay.Version != result.Version || len(r.SaveCalls()) != 1 || len(r.RememberCalls()) != 1 {
				t.Fatal("rejected decision replay changed the result or saved twice", err)
			}
		})
	}
}

func TestSingleTickLateDisbursementFailureSavesOnlyCatchUp(t *testing.T) {
	s := atomicityLoan(t, domain.MaxMoney, 2147483647)
	now := s.Loan.OpenedAt.AddDate(0, 0, 1)
	u, r, saved := atomicityUseCase(t, s, now)
	if err := u.Tick(context.Background(), s.Loan.ID); err != nil {
		t.Fatal(err)
	}
	if *saved == nil {
		t.Fatal("catch-up was not saved")
	}
	got := *saved
	if got.Loan.Principal.Amount != 0 || got.Loan.TotalDisbursed.Amount != 0 || got.Loan.Interest.Amount != 0 || got.Unbilled != 0 || got.Loan.AsOf != domain.Day(now) || got.Loan.Version != 2 || got.Tranches[0].Status != domain.StatusPending || got.Tranches[0].ProcessedAt != nil || got.Reserved() != domain.MaxMoney {
		t.Fatalf("failed SINGLE disbursement leaked into saved state: %+v", got)
	}
	if len(got.Transactions) != 1 || got.Transactions[0].Kind != "INTEREST_ACCRUAL" || got.Transactions[0].Amount.Amount != 0 || got.Transactions[0].RequestID != nil {
		t.Fatalf("failed SINGLE disbursement has a posting: %+v", got.Transactions)
	}
	for _, row := range got.Schedule {
		if row.PrincipalDue.Amount != 0 || row.InterestDue.Amount != 0 {
			t.Fatal("failed SINGLE disbursement changed the schedule")
		}
	}
	if err := u.Tick(context.Background(), s.Loan.ID); err != nil || len(r.SaveCalls()) != 1 {
		t.Fatal("retry duplicated catch-up or saved a failed disbursement", err)
	}
}

func TestSuccessfulDecisionReturnsAndRemembersCommittedRequest(t *testing.T) {
	for _, operation := range []string{domain.KindTranche, domain.KindRepayment} {
		t.Run(operation, func(t *testing.T) {
			s := atomicityLoan(t, 365000, 1000)
			id, outcome, status := s.Tranches[0].ID, domain.DecisionApprove, domain.StatusDisbursed
			if operation == domain.KindRepayment {
				if err := s.Disburse(id, s.Loan.OpenedAt); err != nil {
					t.Fatal(err)
				}
				id, outcome, status = uuid.New(), domain.DecisionConfirm, domain.StatusPosted
				if err := s.Request(id, 1000, domain.KindEarlyPartial, 1, s.Loan.OpenedAt); err != nil {
					t.Fatal(err)
				}
			}
			u, r, saved := atomicityUseCase(t, s, s.Loan.OpenedAt)
			in := Decision{LoanID: s.Loan.ID, RequestID: id, ActorID: uuid.New(), Key: uuid.New(), Expected: 1, Operation: operation, Outcome: outcome}
			result, err := u.Decide(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			var response domain.Request
			if err = json.Unmarshal(result.Body, &response); err != nil || response.Status != status || response.ProcessedAt == nil {
				t.Fatalf("response refers to an uncommitted request: %s, %v", result.Body, err)
			}
			if *saved == nil || (*saved).Loan.Version != result.Version || len(r.SaveCalls()) != 1 || len(r.RememberCalls()) != 1 {
				t.Fatal("successful decision was not saved and remembered")
			}
			replay, err := u.Decide(context.Background(), in)
			if err != nil || string(replay.Body) != string(result.Body) || len(r.SaveCalls()) != 1 {
				t.Fatal("successful decision replay changed the result", err)
			}
		})
	}
}
