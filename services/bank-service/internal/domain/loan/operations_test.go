package loan

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func testLoan(t *testing.T, mode string, amount int64, rate int) *State {
	t.Helper()
	now := time.Date(2024, 1, 31, 12, 0, 0, 0, time.UTC)
	terms := SingleTerms()
	if mode != "SINGLE" {
		terms.Mode = mode
		d := "2024-12-31"
		terms.Deadline = &d
	}
	s, e := New(uuid.New(), uuid.New(), "Заёмщик", amount, 12, rate, terms, now)
	if e != nil {
		t.Fatal(e)
	}
	return s
}

func TestDailyInterest(t *testing.T) {
	for _, tt := range []struct {
		p    int64
		r    int
		want int64
	}{{365000, 1000, 100}, {0, 1000, 0}, {1825, 1000, 1}, {1824, 1000, 0}, {MaxMoney, 2147483647, 0}} {
		got, e := DailyInterest(tt.p, tt.r)
		if tt.p == MaxMoney {
			if e == nil {
				t.Fatal("expected overflow")
			}
			continue
		}
		if e != nil || got != tt.want {
			t.Fatalf("%+v: %d %v", tt, got, e)
		}
	}
}

func TestSingleSecurityAndRetry(t *testing.T) {
	s := testLoan(t, "SINGLE", 365000, 1000)
	s.Loan.Terms.SecurityRequirements = []SecurityRequirement{{Kind: "GUARANTEE", Description: "Договор"}}
	id := s.Tranches[0].ID
	if s.Disburse(id, s.Loan.OpenedAt) == nil {
		t.Fatal("unverified security allowed")
	}
	s.Loan.Securities = []Security{{Kind: "GUARANTEE", Status: "VERIFIED"}}
	if e := s.Disburse(id, s.Loan.OpenedAt); e != nil {
		t.Fatal(e)
	}
	if s.Disburse(id, s.Loan.OpenedAt) == nil || len(s.Transactions) != 1 {
		t.Fatal("duplicate disbursement")
	}
	now := s.Loan.OpenedAt.AddDate(0, 0, 1)
	if e := s.CatchUp(now); e != nil {
		t.Fatal(e)
	}
	if e := s.CatchUp(now); e != nil {
		t.Fatal(e)
	}
	if s.Loan.Interest.Amount != 100 || len(s.Transactions) != 2 {
		t.Fatalf("interest/replay %+v", s.Loan)
	}
}

func TestNonRevolvingLimit(t *testing.T) {
	s := testLoan(t, "NON_REVOLVING_LINE", 100000000, 0)
	now := s.Loan.OpenedAt
	for _, amount := range []int64{30000000, 20000000} {
		id := uuid.New()
		if e := s.Request(id, amount, "TRANCHE", s.Loan.Version, now); e != nil {
			t.Fatal(e)
		}
		if e := s.Disburse(id, now); e != nil {
			t.Fatal(e)
		}
	}
	id := uuid.New()
	if e := s.Request(id, 10000000, "EARLY_PARTIAL", s.Loan.Version, now); e != nil {
		t.Fatal(e)
	}
	if e := s.Repay(id, now); e != nil {
		t.Fatal(e)
	}
	if s.Loan.Available.Amount != 50000000 || s.Loan.Principal.Amount != 40000000 {
		t.Fatalf("%+v", s.Loan)
	}
	id = uuid.New()
	if e := s.Request(id, 50000000, "TRANCHE", s.Loan.Version, now); e != nil {
		t.Fatal(e)
	}
	if e := s.Request(uuid.New(), 1, "TRANCHE", s.Loan.Version, now); e != nil {
		t.Fatal(e)
	}
	if s.Tranches[len(s.Tranches)-1].Status != "REJECTED" || s.Loan.Available.Amount != 0 {
		t.Fatal("reservation exceeded limit")
	}
	if e := s.CatchUp(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)); e != nil {
		t.Fatal(e)
	}
	if s.Reserved() != 0 || s.Loan.Available.Amount != 0 {
		t.Fatal("expiry kept reservation")
	}
}

func TestMonthDatesAndMaturity(t *testing.T) {
	s := testLoan(t, "SINGLE", 1200, 0)
	if s.Schedule[0].Due != "2024-02-29" || s.Schedule[1].Due != "2024-03-31" || s.Schedule[11].Due != s.Loan.Maturity {
		t.Fatal(s.Schedule)
	}
	if e := s.Disburse(s.Tranches[0].ID, s.Loan.OpenedAt); e != nil {
		t.Fatal(e)
	}
	if e := s.CatchUp(time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC)); e != nil {
		t.Fatal(e)
	}
	if s.Loan.Status != "OVERDUE" || s.Loan.OverduePrincipal.Amount != 100 || s.Loan.Principal.Amount != 1200 {
		t.Fatalf("%+v", s.Loan)
	}
	id := uuid.New()
	now := time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC)
	if e := s.Request(id, 100, "SCHEDULED", s.Loan.Version, now); e != nil {
		t.Fatal(e)
	}
	if e := s.Repay(id, now); e != nil {
		t.Fatal(e)
	}
	if s.Loan.Status != "ACTIVE" || s.Loan.Principal.Amount != 1100 {
		t.Fatalf("%+v", s.Loan)
	}
}

func TestEarlyFullChangedAndClosed(t *testing.T) {
	s := testLoan(t, "SINGLE", 365000, 1000)
	now := s.Loan.OpenedAt
	if e := s.Disburse(s.Tranches[0].ID, now); e != nil {
		t.Fatal(e)
	}
	id := uuid.New()
	if e := s.Request(id, 365000, "EARLY_FULL", 1, now); e != nil {
		t.Fatal(e)
	}
	if e := s.CatchUp(now.AddDate(0, 0, 1)); e != nil {
		t.Fatal(e)
	}
	if s.Repay(id, now.AddDate(0, 0, 1)) == nil {
		t.Fatal("stale full accepted")
	}
	s.Repayments[0].Reject("Сумма изменилась", now)
	id = uuid.New()
	if e := s.Request(id, 365100, "EARLY_FULL", 1, now.AddDate(0, 0, 1)); e != nil {
		t.Fatal(e)
	}
	if e := s.Repay(id, now.AddDate(0, 0, 1)); e != nil {
		t.Fatal(e)
	}
	if s.Loan.Status != "CLOSED" || s.Loan.Principal.Amount+s.Loan.Interest.Amount != 0 {
		t.Fatalf("%+v", s.Loan)
	}
}

func TestMaturityDayTrancheCreatesSeparateObligation(t *testing.T) {
	s := testLoan(t, "NON_REVOLVING_LINE", 100000000, 0)
	maturity := s.Loan.Maturity
	s.Loan.Terms.Deadline = &maturity
	now, e := ParseDay(maturity)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.CatchUp(now); e != nil {
		t.Fatal(e)
	}
	before := append([]Schedule{}, s.Schedule...)
	id := uuid.New()
	if e = s.Request(id, 30000000, "TRANCHE", s.Loan.Version, now); e != nil {
		t.Fatal(e)
	}
	if e = s.Disburse(id, now); e != nil {
		t.Fatal(e)
	}
	if len(s.Schedule) != len(before)+1 {
		t.Fatal("separate obligation missing")
	}
	for k, old := range before {
		if old.PrincipalDue != s.Schedule[k].PrincipalDue || old.InterestDue != s.Schedule[k].InterestDue {
			t.Fatal("matured obligation changed")
		}
	}
	last := s.Schedule[len(s.Schedule)-1]
	if last.Due != maturity || last.PrincipalDue.Amount != 30000000 {
		t.Fatal(last)
	}
}
