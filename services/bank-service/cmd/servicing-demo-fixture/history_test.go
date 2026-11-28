package main

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
)

func TestDatedProfilesRemainRunnable(t *testing.T) {
	for _, day := range []string{"2026-11-28", "2027-01-01", "2027-03-29", "2027-03-30", "2027-03-31", "2028-02-29"} {
		for _, scenario := range []string{"scheduled-due", "overdue", "full-changed", "line-expired"} {
			t.Run(day+"/"+scenario, func(t *testing.T) {
				now, err := domain.ParseDay(day)
				if err != nil {
					t.Fatal(err)
				}
				deadline := domain.Day(now.AddDate(0, 0, 1))
				if scenario == "line-expired" {
					deadline = domain.Day(now.AddDate(0, 0, -1))
				}
				terms := domain.SingleTerms()
				terms.Mode, terms.Deadline = domain.ModeLine, &deadline
				source, err := domain.New(uuid.New(), uuid.New(), "Borrower", 100_000_000, 12, 1800, terms, now)
				if err != nil {
					t.Fatal(err)
				}
				s, err := history(source, scenario, now)
				if err != nil {
					t.Fatal(err)
				}
				if s.Loan.ID != source.Loan.ID || s.Loan.AsOf != day || s.Loan.Principal.Amount != trancheAmount ||
					s.Tranches[0].LoanID != s.Loan.ID || s.Tranches[0].Status != domain.StatusDisbursed {
					t.Fatal("incorrect disbursement or loan identity")
				}
				if source.Loan.OpenedAt != now || len(source.Tranches) != 0 || len(source.Transactions) != 0 {
					t.Fatal("history modified its source")
				}
				daily, err := domain.DailyInterest(trancheAmount, s.Loan.Rate)
				if err != nil {
					t.Fatal(err)
				}
				if err := verifyScenario(s, scenario, now, daily); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func verifyScenario(s *domain.State, scenario string, now time.Time, daily int64) error {
	l := s.Loan
	switch scenario {
	case "line-expired":
		if l.Available.Amount != 0 || s.Reserved() != 0 || len(s.Tranches) != 2 ||
			s.Tranches[1].Status != domain.StatusRejected || s.Tranches[1].Amount.Amount != 50_000_00 ||
			s.Tranches[1].PublicReason == nil || *s.Tranches[1].PublicReason != "Срок выборки завершён" {
			return errors.New("expected expiry rejection and released reservation")
		}
		id := uuid.New()
		if err := s.Request(id, l.Principal.Amount+l.Interest.Amount, domain.KindEarlyFull, l.Version, now); err != nil {
			return err
		}
		if err := s.Repay(id, now); err != nil {
			return err
		}
		if s.Loan.Status != domain.StatusClosed {
			return errors.New("expected closed line after full repayment outside drawdown period")
		}
	case "full-changed":
		if l.Interest.Amount != daily || len(s.Repayments) != 1 || s.Repayments[0].Status != domain.StatusPending ||
			s.Repayments[0].Kind != domain.KindEarlyFull || s.Repayments[0].Amount.Amount != trancheAmount {
			return errors.New("expected yesterday's pending full payoff quote")
		}
		return verifyChangedPayoffError(s.Repay(s.Repayments[0].ID, now))
	case "scheduled-due", "overdue":
		due := now
		status := domain.StatusActive
		if scenario == "overdue" {
			due = now.AddDate(0, 0, -1)
			status = domain.StatusOverdue
		}
		row := l.NextPayment
		if row == nil || row.Due != domain.Day(due) || row.InterestDue.Amount != daily || row.PrincipalDue.Amount == 0 || l.Status != status {
			return errors.New("unexpected scheduled obligation")
		}
		id := uuid.New()
		if err := s.Request(id, row.PrincipalDue.Amount+row.InterestDue.Amount, domain.KindScheduled, l.Version, now); err != nil {
			return err
		}
		if err := s.Repay(id, now); err != nil {
			return err
		}
		if s.Loan.Status != domain.StatusActive || s.Loan.OverduePrincipal.Amount+s.Loan.OverdueInterest.Amount != 0 {
			return errors.New("scheduled repayment did not settle all due obligations")
		}
	}
	return nil
}

func verifyChangedPayoffError(err error) error {
	var rule *domain.Error
	if !errors.As(err, &rule) || rule.Code != "EARLY_FULL_AMOUNT_CHANGED" {
		return errors.New("expected changed payoff rejection on confirmation")
	}
	return nil
}

func TestFinalPaymentClosesLineAccordingToSchedule(t *testing.T) {
	for _, tc := range []struct{ day, maturity string }{
		{"2026-11-28", "2026-11-28"},
		{"2027-01-01", "2027-01-01"},
		{"2027-03-31", "2027-03-31"},
		{"2028-02-29", "2028-02-28"},
		{"2029-02-28", "2029-02-28"},
	} {
		t.Run(tc.day, func(t *testing.T) {
			now, err := domain.ParseDay(tc.day)
			if err != nil {
				t.Fatal(err)
			}
			deadline := domain.Day(now.AddDate(0, 0, -2))
			terms := domain.SingleTerms()
			terms.Mode, terms.Deadline = domain.ModeLine, &deadline
			signed, err := domain.New(uuid.New(), uuid.New(), "Borrower", 100_000_000, 12, 1600, terms, now)
			if err != nil {
				t.Fatal(err)
			}
			s, err := history(signed, "final-scheduled", now)
			if err != nil {
				t.Fatal(err)
			}
			if len(s.Schedule) != 12 || s.Loan.Maturity != tc.maturity || s.Loan.ID != signed.Loan.ID ||
				s.Loan.ApplicationID != signed.Loan.ApplicationID || signed.Loan.OpenedAt != now {
				t.Fatal("expected the original contract identity and a twelve-month term")
			}
			final := assertFinalScheduledObligation(t, s, deadline, tc.maturity)
			wantStatus := domain.StatusActive
			if tc.maturity < tc.day {
				wantStatus = domain.StatusOverdue
			}
			if s.Loan.Status != wantStatus {
				t.Fatalf("expected %s on %s, got %s", wantStatus, tc.day, s.Loan.Status)
			}
			id := uuid.New()
			if err := s.Request(id, final.PrincipalDue.Amount+final.InterestDue.Amount, domain.KindScheduled, s.Loan.Version, now); err != nil {
				t.Fatal(err)
			}
			if err := s.Repay(id, now); err != nil {
				t.Fatal(err)
			}
			if s.Loan.Status != domain.StatusClosed || s.Loan.Principal.Amount+s.Loan.Interest.Amount != 0 ||
				s.Repayments[0].Status != domain.StatusPosted || s.Schedule[11].Status != "PAID" {
				t.Fatal("final scheduled payment must settle the obligation and close the loan")
			}
		})
	}
}

func assertFinalScheduledObligation(t *testing.T, s *domain.State, deadline, maturity string) domain.Schedule {
	t.Helper()
	for _, row := range s.Schedule[:11] {
		if row.PrincipalDue.Amount != 0 || row.InterestDue.Amount != 0 {
			t.Fatalf("obligation before the only disbursement: %+v", row)
		}
	}
	if len(s.Tranches) != 1 || len(s.Transactions) != 3 || s.Transactions[0].Kind != "DISBURSEMENT" ||
		s.Transactions[0].Date != deadline || s.Transactions[0].Amount.Amount != trancheAmount {
		t.Fatal("expected only a disbursement on the drawdown deadline and two days of interest")
	}
	final := s.Schedule[11]
	if final.Due != maturity || final.PrincipalDue.Amount != trancheAmount || final.InterestDue.Amount != 2*13_151 ||
		s.Loan.Available.Amount != 0 || s.Loan.NextPayment == nil || s.Loan.NextPayment.ID != final.ID {
		t.Fatalf("unexpected final obligation: %+v", final)
	}
	return final
}
