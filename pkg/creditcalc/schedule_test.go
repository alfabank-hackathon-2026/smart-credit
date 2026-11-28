package creditcalc

import (
	"testing"
	"time"
)

func TestScheduleConservationAndRounding(t *testing.T) {
	for _, terms := range []Terms{{100_000_000, 12, 1800}, {100_000_000, 24, 1800}, {10_001, 12, 0}, {100_000_001, 36, 9999}} {
		s, err := BuildSchedule(terms, time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatal(err)
		}
		var principal, total, interest int64
		for i, p := range s.Payments {
			principal += p.PrincipalKopecks
			total += p.PaymentKopecks
			interest += p.InterestKopecks
			if p.PaymentKopecks != p.PrincipalKopecks+p.InterestKopecks || p.BalanceKopecks < 0 {
				t.Fatal(p)
			}
			if i == 0 && p.Period != "2026-02" {
				t.Fatal(p.Period)
			}
		}
		if principal != terms.AmountKopecks || total != s.TotalPaymentKopecks || interest != s.TotalInterestKopecks || s.Payments[len(s.Payments)-1].BalanceKopecks != 0 {
			t.Fatal(s)
		}
	}
	a, _ := BuildSchedule(Terms{100_000_000, 12, 1800}, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	b, _ := BuildSchedule(Terms{100_000_000, 24, 1800}, time.Now())
	if a.PaymentKopecks != 9862098 || b.PaymentKopecks >= a.PaymentKopecks || b.TotalInterestKopecks <= a.TotalInterestKopecks {
		t.Fatal(a.PaymentKopecks, b.PaymentKopecks)
	}
}

func TestScheduleRejectsBounds(t *testing.T) {
	for _, v := range []Terms{{0, 12, 1800}, {100, 0, 1800}, {100, 121, 1800}, {100, 12, -1}, {MaxMoney + 1, 12, 0}} {
		if _, err := BuildSchedule(v, time.Now()); err == nil {
			t.Fatal(v)
		}
	}
}

// BANK-01: an annuity passed 93,000 RUB although the contract's first
// differentiated payment for 31 days exceeds it.
func TestBANK01ContractPayment(t *testing.T) {
	s, err := BuildSchedule(Terms{100_000_000, 12, 1800}, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if s.Payments[0].PaymentKopecks != 9_862_098 {
		t.Fatalf("first contract payment = %d, want 9862098", s.Payments[0].PaymentKopecks)
	}
	if s.PaymentKopecks <= 9_300_000 {
		t.Fatal("BANK-01 incorrectly fits customer limit")
	}
}

func TestCalendarAndMaximumTail(t *testing.T) {
	for _, tc := range []struct{ start, first, second string }{{"2026-01-31", "2026-02-28", "2026-03-31"}, {"2028-01-31", "2028-02-29", "2028-03-31"}, {"2028-02-29", "2028-03-29", "2028-04-29"}} {
		day, _ := time.Parse(time.DateOnly, tc.start)
		s, err := BuildSchedule(Terms{10_001, 12, 0}, day)
		if err != nil {
			t.Fatal(err)
		}
		if s.Payments[0].DueDate != tc.first || s.Payments[1].DueDate != tc.second || s.PaymentKopecks != 838 || s.Payments[11].PaymentKopecks != 838 {
			t.Fatal(tc, s)
		}
	}
}
