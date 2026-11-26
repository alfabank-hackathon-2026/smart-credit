package loan

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
)

func stateSnapshot(t *testing.T, s *State) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func requireRule(t *testing.T, err error, code string) {
	t.Helper()
	var rule *Error
	if !errors.As(err, &rule) || rule.Status != 422 || rule.Code != code {
		t.Fatalf("want 422 %s, got %v", code, err)
	}
}

func TestDisburseForecastFailureLeavesStateUnchanged(t *testing.T) {
	s := testLoan(t, ModeSingle, MaxMoney, 2147483647)
	before := stateSnapshot(t, s)
	requireRule(t, s.Disburse(s.Tranches[0].ID, s.Loan.OpenedAt), "AMOUNT_OVERFLOW")
	if stateSnapshot(t, s) != before {
		t.Fatal("failed disbursement changed balances, request, schedule or ledger")
	}
}

func TestRepayRebuildFailureLeavesStateUnchanged(t *testing.T) {
	s := testLoan(t, ModeSingle, 365000, 1000)
	now := s.Loan.OpenedAt
	if err := s.Disburse(s.Tranches[0].ID, now); err != nil {
		t.Fatal(err)
	}
	s.Loan.Interest = RUB(100)
	s.Unbilled = 100
	id := uuid.New()
	if err := s.Request(id, 200, KindEarlyPartial, s.Loan.Version, now); err != nil {
		t.Fatal(err)
	}
	// The first future row can be rebuilt; a later row fails after payment allocation.
	s.Schedule[1].Due = "invalid-date"
	before := stateSnapshot(t, s)
	requireRule(t, s.Repay(id, now), "INVALID_DATE")
	if stateSnapshot(t, s) != before {
		t.Fatal("failed repayment changed balances, allocation, unbilled interest or ledger")
	}
}

func TestRepayAllocationFailureLeavesPaidRowsUnchanged(t *testing.T) {
	s := testLoan(t, ModeSingle, 365000, 0)
	now := s.Loan.OpenedAt
	if err := s.Disburse(s.Tranches[0].ID, now); err != nil {
		t.Fatal(err)
	}
	// An inconsistent actual interest obligation is detected after rows are allocated.
	s.Schedule[0].Due = Day(now)
	s.Schedule[0].InterestDue = RUB(200)
	id := uuid.New()
	if err := s.Request(id, 200, KindScheduled, s.Loan.Version, now); err != nil {
		t.Fatal(err)
	}
	before := stateSnapshot(t, s)
	requireRule(t, s.Repay(id, now), "INVALID_ALLOCATION")
	if stateSnapshot(t, s) != before {
		t.Fatal("failed allocation changed paid schedule rows")
	}
}

func TestRebuildFailureLeavesEarlierRowsUnchanged(t *testing.T) {
	s := testLoan(t, ModeSingle, 365000, 1000)
	s.Loan.Principal = RUB(365000)
	s.Schedule[1].Due = "invalid-date"
	before := stateSnapshot(t, s)
	requireRule(t, s.Rebuild(Day(s.Loan.OpenedAt)), "INVALID_DATE")
	if stateSnapshot(t, s) != before {
		t.Fatal("failed rebuild partially changed the schedule")
	}
}
