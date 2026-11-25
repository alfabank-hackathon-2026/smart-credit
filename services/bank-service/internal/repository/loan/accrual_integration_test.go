package loanrepository_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
	repository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/loan"
	servicing "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/loan"
)

type clockRepository struct {
	*repository.Repository
	date time.Time
}

func (r *clockRepository) Now(context.Context) (time.Time, error) { return r.date, nil }
func TestCatchUpRestartStaleFullAndOverdueAllocation(t *testing.T) {
	f := setup(t, "SINGLE", 365000, 1000)
	ctx := context.Background()
	if e := f.u.Tick(ctx, f.loan); e != nil {
		t.Fatal(e)
	}
	full := f.request(t, "EARLY_FULL", 365000)
	opened := f.state(t).Loan.OpenedAt
	clock := &clockRepository{Repository: f.r, date: opened.AddDate(0, 0, 3)}
	future := servicing.New(clock, f.tx)
	in := servicing.Decision{LoanID: f.loan, RequestID: full, ActorID: uuid.New(), Key: uuid.New(), Expected: f.state(t).Loan.Version, Operation: "REPAYMENT", Outcome: "CONFIRM"}
	if _, e := future.Decide(ctx, in); e != nil {
		t.Fatal(e)
	}
	s := f.state(t)
	if s.Loan.Interest.Amount != 300 || s.Repayments[0].Status != "REJECTED" || len(s.Transactions) != 4 {
		t.Fatalf("%+v", s)
	}
	if e := servicing.New(clock, f.tx).Tick(ctx, f.loan); e != nil {
		t.Fatal(e)
	}
	if len(f.state(t).Transactions) != 4 {
		t.Fatal("restart duplicated accrual")
	}
	clock.date = domain.MonthDate(opened, 1).AddDate(0, 0, 1)
	if e := future.Tick(ctx, f.loan); e != nil {
		t.Fatal(e)
	}
	s = f.state(t)
	overdue := s.Loan.OverduePrincipal.Amount + s.Loan.OverdueInterest.Amount
	if s.Loan.Status != "OVERDUE" || overdue <= 0 || s.Loan.OverdueInterest.Amount >= s.Loan.Interest.Amount {
		t.Fatalf("%+v", s.Loan)
	}
	id := uuid.New()
	fingerprint := make([]byte, 32)
	if _, e := future.Receive(ctx, servicing.Command{EventID: uuid.New(), LoanID: f.loan, OrgID: f.org, RequestID: id, CommandVersion: 1, Expected: s.Loan.Version, Amount: overdue, Kind: "SCHEDULED", Correlation: id.String(), Fingerprint: fingerprint}); e != nil {
		t.Fatal(e)
	}
	in = servicing.Decision{LoanID: f.loan, RequestID: id, ActorID: uuid.New(), Key: uuid.New(), Expected: f.state(t).Loan.Version, Operation: "REPAYMENT", Outcome: "CONFIRM"}
	if _, e := future.Decide(ctx, in); e != nil {
		t.Fatal(e)
	}
	s = f.state(t)
	if s.Loan.Status != "ACTIVE" || s.Loan.OverduePrincipal.Amount != 0 || s.Loan.OverdueInterest.Amount != 0 {
		t.Fatalf("%+v", s.Loan)
	}
	if s.Loan.Interest.Amount != 100 {
		t.Fatal("future interest consumed scheduled principal", s.Loan.Interest.Amount)
	}
}

func TestLineExpiryClosesUndrawnAndRepaidLine(t *testing.T) {
	for _, drawn := range []bool{false, true} {
		t.Run(time.Now().Format("150405")+map[bool]string{true: "drawn", false: "undrawn"}[drawn], func(t *testing.T) {
			f := setup(t, "NON_REVOLVING_LINE", 100000000, 0)
			ctx := context.Background()
			if drawn {
				id := f.request(t, "TRANCHE", 30000000)
				f.decide(t, id, "TRANCHE")
				id = f.request(t, "EARLY_FULL", 30000000)
				f.decide(t, id, "REPAYMENT")
				if f.state(t).Loan.Status != "REPAID" {
					t.Fatal("line closed before deadline")
				}
			}
			f.request(t, "TRANCHE", 20000000)
			s := f.state(t)
			deadline, e := domain.ParseDay(*s.Loan.Terms.Deadline)
			if e != nil {
				t.Fatal(e)
			}
			future := servicing.New(&clockRepository{Repository: f.r, date: deadline.AddDate(0, 0, 1)}, f.tx)
			if e = future.Tick(ctx, f.loan); e != nil {
				t.Fatal(e)
			}
			s = f.state(t)
			if s.Loan.Status != "CLOSED" || s.Loan.Available.Amount != 0 || s.Reserved() != 0 {
				t.Fatalf("%+v", s.Loan)
			}
		})
	}
}

func TestMaturityTranchePersistsSeparateDueToday(t *testing.T) {
	f := setup(t, "NON_REVOLVING_LINE", 100000000, 0, func(terms *domain.Terms, now time.Time) {
		d := domain.Day(domain.MonthDate(now, 12))
		terms.Deadline = &d
	})
	ctx := context.Background()
	s := f.state(t)
	maturity, e := domain.ParseDay(s.Loan.Maturity)
	if e != nil {
		t.Fatal(e)
	}
	future := servicing.New(&clockRepository{Repository: f.r, date: maturity}, f.tx)
	id := uuid.New()
	if _, e = future.Receive(ctx, servicing.Command{EventID: uuid.New(), LoanID: f.loan, OrgID: f.org, RequestID: id, CommandVersion: 1, Expected: 1, Amount: 30000000, Kind: "TRANCHE", Correlation: id.String(), Fingerprint: make([]byte, 32)}); e != nil {
		t.Fatal(e)
	}
	if _, e = future.Decide(ctx, servicing.Decision{LoanID: f.loan, RequestID: id, ActorID: uuid.New(), Key: uuid.New(), Expected: 2, Operation: "TRANCHE", Outcome: "APPROVE"}); e != nil {
		t.Fatal(e)
	}
	s = f.state(t)
	if len(s.Schedule) != 13 || s.Loan.Principal.Amount != 30000000 {
		t.Fatal(s)
	}
	var rows int
	if e = f.db.QueryRow(ctx, "SELECT count(*) FROM loan_schedule WHERE loan_id=$1 AND due_date=$2", f.loan, s.Loan.Maturity).Scan(&rows); e != nil || rows != 2 {
		t.Fatal(rows, e)
	}
}
