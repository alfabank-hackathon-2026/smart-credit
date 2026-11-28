package loan

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/creditcalc"
	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
)

type bank01Opening struct {
	offer   SignedOffer
	created *domain.State
}

func (r *bank01Opening) LoadSigned(context.Context, uuid.UUID) (SignedOffer, error) {
	return r.offer, nil
}

func (r *bank01Opening) Securities(context.Context, uuid.UUID) ([]domain.Security, error) {
	return []domain.Security{}, nil
}

func (r *bank01Opening) Create(_ context.Context, s *domain.State, _ string) error {
	r.created = s
	return nil
}

func (r *bank01Opening) ReopenUnfunded(context.Context, uuid.UUID, SignedOffer, time.Time, string) (uuid.UUID, error) {
	return *r.offer.LoanID, nil
}

func TestBANK01AffordableSignedCreditOpensAndDisburses(t *testing.T) {
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	// Thirteen months is an affordable alternative for the original 93,000 RUB ceiling.
	schedule, err := creditcalc.BuildSchedule(creditcalc.Terms{AmountKopecks: 100_000_000, TermMonths: 13, RateBPS: 1800}, day)
	if err != nil {
		t.Fatal(err)
	}
	cap := int64(9_300_000)
	terms := domain.SingleTerms()
	terms.ScheduleDate = "2026-01-01"
	terms.PaymentSchedule = schedule.Payments
	terms.PaymentLimit = &cap
	r := &bank01Opening{offer: SignedOffer{OrgID: uuid.New(), Borrower: "BANK-01", Amount: 100_000_000, Months: 13, Rate: 1800, Terms: terms}}
	id, err := OpenSigned(context.Background(), r, uuid.New(), day, "BANK-01")
	if err != nil || id == uuid.Nil || r.created == nil {
		t.Fatal(id, err)
	}
	s := r.created
	if err = s.Disburse(s.Tranches[0].ID, day); err != nil {
		t.Fatal(err)
	}
	if s.Loan.TotalDisbursed.Amount != 100_000_000 || s.Tranches[0].Status != domain.StatusDisbursed {
		t.Fatal("affordable credit was not disbursed")
	}
	for i, p := range s.Schedule {
		if p.PrincipalDue.Amount+p.InterestDue.Amount > cap || p.Due != schedule.Payments[i].DueDate || p.InterestDue.Amount != schedule.Payments[i].InterestKopecks {
			t.Fatal(p)
		}
	}
}
