package creditcalc

import (
	"errors"
	"math/big"
	"time"
)

const MaxMoney int64 = 9_007_199_254_740_991

type Terms struct {
	AmountKopecks int64 `json:"amount_kopecks"`
	TermMonths    int   `json:"term_months"`
	RateBPS       int   `json:"rate_bps"`
}

type Payment struct {
	DueDate          string `json:"due_date,omitempty"`
	Number           int    `json:"number"`
	Period           string `json:"period"`
	PaymentKopecks   int64  `json:"payment_kopecks"`
	PrincipalKopecks int64  `json:"principal_kopecks"`
	InterestKopecks  int64  `json:"interest_kopecks"`
	BalanceKopecks   int64  `json:"balance_kopecks"`
}

type Schedule struct {
	Terms
	ScheduleDate         string    `json:"schedule_date,omitempty"`
	Currency             string    `json:"currency"`
	Method               string    `json:"method"`
	PaymentKopecks       int64     `json:"payment_kopecks"`
	TotalPaymentKopecks  int64     `json:"total_payment_kopecks"`
	TotalInterestKopecks int64     `json:"total_interest_kopecks"`
	Payments             []Payment `json:"payments"`
}

func Round(v *big.Rat) int64 {
	n := new(big.Int).Mul(v.Num(), big.NewInt(2))
	n.Add(n, v.Denom())
	return n.Quo(n, new(big.Int).Mul(v.Denom(), big.NewInt(2))).Int64()
}

// DailyInterest uses the contract's ACT_365_FIXED, half-up rounding per day.
func DailyInterest(principal int64, rate int) (int64, error) {
	if principal < 0 || principal > MaxMoney || rate < 0 || int64(rate) > 2147483647 {
		return 0, errors.New("invalid principal or rate")
	}
	n := new(big.Int).Mul(big.NewInt(principal), big.NewInt(int64(rate)))
	n.Add(n, big.NewInt(1825000))
	n.Quo(n, big.NewInt(3650000))
	if !n.IsInt64() || n.Int64() > MaxMoney {
		return 0, errors.New("interest overflow")
	}
	return n.Int64(), nil
}

const Method = "differentiated-act365-daily-half-up-v1"

// MonthDate anchors every payment to the original day, clamping short months.
func MonthDate(open time.Time, months int) time.Time {
	open = open.UTC()
	first := time.Date(open.Year(), open.Month()+time.Month(months), 1, 0, 0, 0, 0, time.UTC)
	return first.AddDate(0, 0, min(open.Day(), first.AddDate(0, 1, -1).Day())-1)
}

// Project is also used by servicing for future obligations. Matured unpaid
// principal earns interest but is excluded from principal redistribution.
func Project(principal, remaining int64, rate int, unbilled int64, asOf time.Time, dates []time.Time) ([]Payment, error) {
	if remaining < 0 || remaining > principal || unbilled < 0 || unbilled > MaxMoney || asOf.IsZero() {
		return nil, errors.New("invalid forecast balance")
	}
	if len(dates) == 0 {
		return []Payment{}, nil
	}
	previous := time.Date(asOf.UTC().Year(), asOf.UTC().Month(), asOf.UTC().Day(), 0, 0, 0, 0, time.UTC)
	part, rest := remaining/int64(len(dates)), remaining%int64(len(dates))
	rows := make([]Payment, 0, len(dates))
	for i, due := range dates {
		if !due.After(previous) {
			return nil, errors.New("invalid payment dates")
		}
		daily, err := DailyInterest(principal, rate)
		if err != nil {
			return nil, err
		}
		days := int64(due.Sub(previous) / (24 * time.Hour))
		if daily > 0 && days > (MaxMoney-unbilled)/daily {
			return nil, errors.New("interest overflow")
		}
		interest := unbilled + daily*days
		repayment := part
		if i == len(dates)-1 {
			repayment += rest
		}
		if repayment > MaxMoney-interest {
			return nil, errors.New("payment overflow")
		}
		principal -= repayment
		rows = append(rows, Payment{Number: i + 1, Period: due.Format("2006-01"), DueDate: due.Format(time.DateOnly), PaymentKopecks: repayment + interest, PrincipalKopecks: repayment, InterestKopecks: interest, BalanceKopecks: principal})
		unbilled = 0
		previous = due
	}
	return rows, nil
}

func BuildSchedule(t Terms, asOf time.Time) (Schedule, error) {
	if t.AmountKopecks <= 0 || t.AmountKopecks > MaxMoney || t.TermMonths < 1 || t.TermMonths > 120 || t.RateBPS < 0 || t.RateBPS > 10000 || asOf.IsZero() {
		return Schedule{}, errors.New("invalid fixed-rate RUB terms")
	}
	dates := make([]time.Time, t.TermMonths)
	for i := range dates {
		dates[i] = MonthDate(asOf, i+1)
	}
	rows, err := Project(t.AmountKopecks, t.AmountKopecks, t.RateBPS, 0, asOf, dates)
	if err != nil {
		return Schedule{}, err
	}
	s := Schedule{Terms: t, Currency: "RUB", Method: Method, ScheduleDate: asOf.UTC().Format(time.DateOnly), Payments: rows}
	for _, p := range rows {
		if s.TotalPaymentKopecks > MaxMoney-p.PaymentKopecks {
			return Schedule{}, errors.New("total exceeds safe integer range")
		}
		s.PaymentKopecks = max(s.PaymentKopecks, p.PaymentKopecks)
		s.TotalPaymentKopecks += p.PaymentKopecks
		s.TotalInterestKopecks += p.InterestKopecks
	}
	return s, nil
}
