package loan

import (
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/creditcalc"
)

func TestBANK01AssessmentContractParity(t *testing.T) {
	for _, day := range []string{"2026-01-01", "2026-01-31", "2028-01-31", "2028-02-29", "2026-04-30"} {
		for _, terms := range []creditcalc.Terms{{AmountKopecks: 100_000_000, TermMonths: 12, RateBPS: 1800}, {AmountKopecks: 10_001, TermMonths: 12, RateBPS: 0}, {AmountKopecks: 100_000_001, TermMonths: 36, RateBPS: 9999}} {
			t.Run(day+"/"+time.Duration(terms.RateBPS).String(), func(t *testing.T) {
				start, _ := ParseDay(day)
				forecast, err := creditcalc.BuildSchedule(terms, start)
				if err != nil {
					t.Fatal(err)
				}
				s, err := New(uuid.New(), uuid.New(), "BANK-01", terms.AmountKopecks, terms.TermMonths, terms.RateBPS, SingleTerms(), start)
				if err != nil {
					t.Fatal(err)
				}
				if err = s.Disburse(s.Tranches[0].ID, start); err != nil {
					t.Fatal(err)
				}
				var total int64
				for i, p := range forecast.Payments {
					row := s.Schedule[i]
					total += row.PrincipalDue.Amount + row.InterestDue.Amount
					if row.Due != p.DueDate || row.PrincipalDue.Amount != p.PrincipalKopecks || row.InterestDue.Amount != p.InterestKopecks {
						t.Fatalf("payment %d forecast=%+v contract=%+v", i, p, row)
					}
				}
				if total != forecast.TotalPaymentKopecks {
					t.Fatal(total, forecast.TotalPaymentKopecks)
				}
			})
		}
	}
}

func TestBANK01FrozenDatesAndDisbursementLimit(t *testing.T) {
	anchor, _ := ParseDay("2026-01-01")
	schedule, err := creditcalc.BuildSchedule(creditcalc.Terms{AmountKopecks: 100_000_000, TermMonths: 12, RateBPS: 1800}, anchor)
	if err != nil {
		t.Fatal(err)
	}
	cap := schedule.PaymentKopecks
	terms := SingleTerms()
	terms.ScheduleDate = "2026-01-01"
	terms.PaymentSchedule = schedule.Payments
	terms.PaymentLimit = &cap
	for _, delay := range []int{0, 1, 15, 30} {
		now := anchor.AddDate(0, 0, delay)
		s, err := New(uuid.New(), uuid.New(), "BANK-01", 100_000_000, 12, 1800, terms, now)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.Disburse(s.Tranches[0].ID, now); err != nil {
			t.Fatal(err)
		}
		for i, p := range s.Schedule {
			if p.Due != schedule.Payments[i].DueDate || p.PrincipalDue.Amount+p.InterestDue.Amount > cap {
				t.Fatal("date moved or cap exceeded", p)
			}
		}
	}
	if _, err = New(uuid.New(), uuid.New(), "BANK-01", 100_000_000, 12, 1800, terms, anchor.AddDate(0, 1, 0)); err == nil {
		t.Fatal("stale signature accepted")
	}
	s, err := New(uuid.New(), uuid.New(), "BANK-01", 100_000_000, 12, 1800, terms, anchor)
	if err != nil {
		t.Fatal(err)
	}
	before := s.operationState()
	if err = s.Disburse(s.Tranches[0].ID, anchor.AddDate(0, 1, 0)); err == nil {
		t.Fatal("late disbursement accepted")
	}
	if !reflect.DeepEqual(*s, before) {
		t.Fatal("failed operation changed signed terms or balances")
	}
	cap--
	if _, err = New(uuid.New(), uuid.New(), "BANK-01", 100_000_000, 12, 1800, terms, anchor); err == nil {
		t.Fatal("manual confirmation bypassed ceiling")
	}
}

func TestBANK01ContractInterestForLeapFebruary(t *testing.T) {
	for _, tc := range []struct {
		start string
		days  int64
	}{{"2026-01-01", 31}, {"2026-01-31", 28}, {"2028-01-31", 29}, {"2028-02-29", 29}} {
		start, _ := ParseDay(tc.start)
		s, err := creditcalc.BuildSchedule(creditcalc.Terms{AmountKopecks: 100_000_000, TermMonths: 12, RateBPS: 1800}, start)
		if err != nil {
			t.Fatal(err)
		}
		if s.Payments[0].InterestKopecks != 49315*tc.days {
			t.Fatalf("%s: %+v", tc.start, s.Payments[0])
		}
	}
}

func TestBANK01DelayedUnfundedRequestEndsWithVisibleReason(t *testing.T) {
	anchor, _ := ParseDay("2026-01-01")
	schedule, err := creditcalc.BuildSchedule(creditcalc.Terms{AmountKopecks: 100_000_000, TermMonths: 12, RateBPS: 1800}, anchor)
	if err != nil {
		t.Fatal(err)
	}
	terms := SingleTerms()
	terms.ScheduleDate = "2026-01-01"
	terms.PaymentSchedule = schedule.Payments
	s, err := New(uuid.New(), uuid.New(), "BANK-01", 100_000_000, 12, 1800, terms, anchor)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.CatchUp(anchor.AddDate(0, 1, 0)); err != nil {
		t.Fatal(err)
	}
	if s.Tranches[0].Status != StatusRejected || s.Tranches[0].PublicReason == nil || s.Loan.TotalDisbursed.Amount != 0 || s.Reserved() != 0 {
		t.Fatalf("late issuance left pending or disbursed: %+v", s.Tranches)
	}
}
