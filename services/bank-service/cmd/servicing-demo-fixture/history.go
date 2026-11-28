package main

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
)

const (
	trancheAmount  int64 = 300_000_00 // RUB kopecks
	expiredLine          = "line-expired"
	changedPayoff        = "full-changed"
	finalScheduled       = "final-scheduled"
)

// priorOpening selects a monthly schedule anchor whose due date falls exactly on due.
// For March 31, for example, January 31 is an anchor and February 28 is not.
func priorOpening(due time.Time) time.Time {
	for n := 1; ; n++ {
		month := time.Date(due.Year(), due.Month()-time.Month(n), 1, 0, 0, 0, 0, time.UTC)
		candidate := month.AddDate(0, 0, due.Day()-1)
		if candidate.Month() == month.Month() {
			return candidate
		}
	}
}

func history(current *domain.State, scenario string, now time.Time) (*domain.State, error) {
	today, err := domain.ParseDay(domain.Day(now))
	if err != nil {
		return nil, err
	}
	yesterday := today.AddDate(0, 0, -1)
	open, funding := yesterday.AddDate(0, 0, -1), yesterday
	l := current.Loan
	if l.Terms.Mode != domain.ModeLine || l.Terms.Deadline == nil || len(l.Terms.SecurityRequirements) != 0 {
		return nil, errors.New("expected an unsecured non-revolving credit line")
	}
	switch scenario {
	case "scheduled-due":
		open = priorOpening(today)
	case "overdue":
		open = priorOpening(yesterday)
		funding = yesterday.AddDate(0, 0, -1)
	case expiredLine:
		deadline, err := domain.ParseDay(*l.Terms.Deadline)
		if err != nil || !deadline.Before(today) {
			return nil, errors.New("line-expired requires a signed drawdown deadline before today (UTC)")
		}
		funding = deadline.AddDate(0, 0, -1)
		open = funding.AddDate(0, 0, -1)
	case finalScheduled:
		funding = today.AddDate(0, 0, -2)
		if len(current.Schedule) != 12 || *l.Terms.Deadline != domain.Day(funding) {
			return nil, errors.New("final-scheduled requires twelve months and a drawdown deadline two UTC days ago")
		}
		// February 29 uses the prior year's February 28; the final payment is then one day overdue.
		open = domain.MonthDate(today, -12)
	case changedPayoff:
		// Yesterday's payoff quote will differ after one day's interest.
	default:
		return nil, fmt.Errorf("unsupported historical profile %q", scenario)
	}
	if scenario != expiredLine && scenario != finalScheduled && *l.Terms.Deadline < domain.Day(today) {
		return nil, errors.New("expected a currently open drawdown period")
	}
	s, err := domain.New(l.ApplicationID, l.OrgID, l.BorrowerName, l.Limit.Amount, len(current.Schedule), l.Rate, l.Terms, open)
	if err != nil {
		return nil, err
	}
	s.Loan.ID = l.ID
	s.Loan.Version = l.Version
	s.Loan.Securities = l.Securities
	for i := range s.Schedule {
		s.Schedule[i].ID = current.Schedule[i].ID
	}
	if scenario == finalScheduled {
		// The line was empty until funding. Its eleven zero instalments need no accrual postings.
		s.Loan.AsOf = domain.Day(funding)
	}
	if err := s.CatchUp(funding); err != nil {
		return nil, err
	}
	tranche := uuid.New()
	if err := s.Request(tranche, trancheAmount, domain.KindTranche, l.Version, funding.Add(9*time.Hour)); err != nil {
		return nil, err
	}
	if err := s.Disburse(tranche, funding.Add(10*time.Hour)); err != nil {
		return nil, fmt.Errorf("historical disbursement: %w", err)
	}
	switch scenario {
	case changedPayoff:
		if err := s.Request(uuid.New(), s.Loan.Principal.Amount+s.Loan.Interest.Amount, domain.KindEarlyFull, l.Version, funding.Add(11*time.Hour)); err != nil {
			return nil, err
		}
	case expiredLine:
		if err := s.Request(uuid.New(), 50_000_00, domain.KindTranche, l.Version, funding.Add(11*time.Hour)); err != nil {
			return nil, err
		}
	}
	if err := s.CatchUp(now); err != nil {
		return nil, err
	}
	return s, nil
}
