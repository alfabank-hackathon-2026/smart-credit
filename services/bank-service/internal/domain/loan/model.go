package loan

import (
	"fmt"
	"reflect"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/creditcalc"
)

const (
	MaxMoney   int64 = 9007199254740991
	DateLayout       = "2006-01-02"
)

type Error struct {
	Code, Message string
	Status        int
}

func (e *Error) Error() string           { return e.Message }
func Invalid(code, message string) error { return &Error{Code: code, Message: message, Status: 422} }

func Conflict(message string) error {
	return &Error{Code: "VERSION_CONFLICT", Message: message, Status: 409}
}

func NotFound() error {
	return &Error{Code: "NOT_FOUND", Message: "Ресурс не найден", Status: 404}
}

type Money struct {
	Amount   int64  `json:"amount_kopecks"`
	Currency string `json:"currency"`
}

func RUB(amount int64) Money { return Money{Amount: amount, Currency: "RUB"} }
func Add(a, b int64) (int64, error) {
	if a < 0 || b < 0 || a > MaxMoney-b {
		return 0, Invalid("AMOUNT_OVERFLOW", "Сумма превышает допустимый предел")
	}
	return a + b, nil
}

func DailyInterest(principal int64, rate int) (int64, error) {
	if principal < 0 || principal > MaxMoney || rate < 0 || int64(rate) > 2147483647 {
		return 0, Invalid("INVALID_AMOUNT", "Некорректный остаток или ставка")
	}
	v, err := creditcalc.DailyInterest(principal, rate)
	if err != nil {
		return 0, Invalid("AMOUNT_OVERFLOW", "Переполнение процентов")
	}
	return v, nil
}

func Day(t time.Time) string { return t.UTC().Format(DateLayout) }
func ParseDay(s string) (time.Time, error) {
	t, e := time.Parse(DateLayout, s)
	if e != nil || Day(t) != s {
		return time.Time{}, Invalid("INVALID_DATE", "Некорректная дата")
	}
	return t, nil
}

func MonthDate(open time.Time, months int) time.Time {
	return creditcalc.MonthDate(open, months)
}

type SecurityRequirement struct {
	Kind        string `json:"kind"`
	Description string `json:"description"`
	Coverage    *Money `json:"coverage_amount,omitempty"`
}
type Security struct {
	ID           uuid.UUID   `json:"id"`
	Kind         string      `json:"kind"`
	ProviderName string      `json:"provider_name"`
	ProviderINN  *string     `json:"provider_inn,omitempty"`
	Description  string      `json:"description"`
	Coverage     *Money      `json:"coverage_amount,omitempty"`
	DocumentIDs  []uuid.UUID `json:"document_ids"`
	Status       string      `json:"status"`
	PublicReason *string     `json:"public_reason,omitempty"`
}
type Terms struct {
	ScheduleDate    string               `json:"schedule_date,omitempty"`
	PaymentLimit    *int64               `json:"payment_limit_kopecks,omitempty"`
	PaymentSchedule []creditcalc.Payment `json:"payment_schedule,omitempty"`

	Mode                 string                `json:"financing_mode"`
	Deadline             *string               `json:"drawdown_deadline,omitempty"`
	Method               string                `json:"repayment_method"`
	DayCount             string                `json:"interest_day_count"`
	SecurityRequirements []SecurityRequirement `json:"security_requirements"`
}

func SingleTerms() Terms {
	return Terms{Mode: ModeSingle, Method: "DIFFERENTIATED", DayCount: "ACT_365_FIXED", SecurityRequirements: []SecurityRequirement{}}
}

func (t Terms) Validate(open time.Time, months int) error {
	if months < 1 || months > 60 || t.Method != "DIFFERENTIATED" || t.DayCount != "ACT_365_FIXED" {
		return Invalid("INVALID_TERMS", "Допустим срок от 1 до 60 месяцев и дифференцированное погашение ACT_365_FIXED")
	}
	switch t.Mode {
	case ModeSingle:
		if t.Deadline != nil {
			return Invalid("INVALID_DEADLINE", "Для разового кредита срок выборки не задаётся")
		}
	case ModeLine:
		if t.Deadline == nil {
			return Invalid("INVALID_DEADLINE", "Для линии требуется срок выборки")
		}
		d, e := ParseDay(*t.Deadline)
		if e != nil || d.After(MonthDate(open, months)) {
			return Invalid("INVALID_DEADLINE", "Срок выборки должен находиться в пределах срока кредита")
		}
	default:
		return Invalid("INVALID_MODE", "Неизвестный режим финансирования")
	}
	for _, r := range t.SecurityRequirements {
		if (r.Kind != "GUARANTEE" && r.Kind != "COLLATERAL") || r.Description == "" || (r.Coverage != nil && (r.Coverage.Currency != "RUB" || r.Coverage.Amount < 0 || r.Coverage.Amount > MaxMoney)) {
			return Invalid("INVALID_SECURITY", "Некорректные требования обеспечения")
		}
	}
	return nil
}

type Loan struct {
	ID               uuid.UUID  `json:"id"`
	ApplicationID    uuid.UUID  `json:"application_id"`
	OrgID            uuid.UUID  `json:"org_id"`
	BorrowerName     string     `json:"borrower_name"`
	Status           string     `json:"status"`
	Terms            Terms      `json:"terms"`
	Limit            Money      `json:"limit_amount"`
	Rate             int        `json:"rate_bps"`
	TotalDisbursed   Money      `json:"total_disbursed"`
	Available        Money      `json:"available_limit"`
	Principal        Money      `json:"principal_outstanding"`
	Interest         Money      `json:"accrued_interest"`
	OverduePrincipal Money      `json:"overdue_principal"`
	OverdueInterest  Money      `json:"overdue_interest"`
	Securities       []Security `json:"securities"`
	OpenedAt         time.Time  `json:"opened_at"`
	Maturity         string     `json:"maturity_date"`
	AsOf             string     `json:"as_of_date"`
	Version          int64      `json:"version"`
	NextPayment      *Schedule  `json:"next_payment,omitempty"`
}
type Schedule struct {
	ID            uuid.UUID `json:"id"`
	Due           string    `json:"due_date"`
	PrincipalDue  Money     `json:"principal_due"`
	InterestDue   Money     `json:"interest_due"`
	PrincipalPaid Money     `json:"principal_paid"`
	InterestPaid  Money     `json:"interest_paid"`
	Status        string    `json:"status"`
}
type Request struct {
	ID               uuid.UUID  `json:"id"`
	LoanID           uuid.UUID  `json:"loan_id"`
	Amount           Money      `json:"amount"`
	Kind             string     `json:"kind,omitempty"`
	Status           string     `json:"status"`
	RequestedAt      time.Time  `json:"requested_at"`
	ProcessedAt      *time.Time `json:"processed_at,omitempty"`
	PrincipalApplied *Money     `json:"principal_applied,omitempty"`
	InterestApplied  *Money     `json:"interest_applied,omitempty"`
	PublicReason     *string    `json:"public_reason,omitempty"`
}
type Posting struct {
	ID        uuid.UUID  `json:"id"`
	LoanID    uuid.UUID  `json:"loan_id"`
	Kind      string     `json:"kind"`
	Amount    Money      `json:"amount"`
	Principal Money      `json:"principal_component"`
	Interest  Money      `json:"interest_component"`
	Date      string     `json:"business_date"`
	PostedAt  time.Time  `json:"posted_at"`
	RequestID *uuid.UUID `json:"request_id,omitempty"`
}
type State struct {
	Loan         Loan       `json:"loan"`
	Schedule     []Schedule `json:"schedule"`
	Tranches     []Request  `json:"tranche_requests"`
	Repayments   []Request  `json:"repayments"`
	Transactions []Posting  `json:"transactions"`
	Unbilled     int64      `json:"unbilled_interest"`
}

func New(application, org uuid.UUID, borrower string, amount int64, months, rate int, terms Terms, now time.Time) (*State, error) {
	if amount <= 0 || amount > MaxMoney || rate < 0 || int64(rate) > 2147483647 {
		return nil, Invalid("INVALID_AMOUNT", "Некорректная сумма или ставка")
	}
	if e := terms.Validate(now, months); e != nil {
		return nil, e
	}
	anchor := now
	if terms.ScheduleDate != "" {
		var err error
		anchor, err = ParseDay(terms.ScheduleDate)
		if err != nil {
			return nil, err
		}
		if terms.Mode != ModeSingle || now.Before(anchor) || !now.Before(MonthDate(anchor, 1)) {
			return nil, Invalid("SCHEDULE_REOFFER_REQUIRED", "Нужны новый график и согласие клиента")
		}
		schedule, err := creditcalc.BuildSchedule(creditcalc.Terms{AmountKopecks: amount, TermMonths: months, RateBPS: rate}, anchor)
		if err != nil || !reflect.DeepEqual(schedule.Payments, terms.PaymentSchedule) {
			return nil, Invalid("INVALID_TERMS", "График не соответствует условиям")
		}
		if terms.PaymentLimit != nil && schedule.PaymentKopecks > *terms.PaymentLimit {
			return nil, Invalid("PREFERRED_PAYMENT_EXCEEDED", "Платёж превышает максимум клиента")
		}
	}
	s := &State{Loan: Loan{
		ID: uuid.New(), ApplicationID: application, OrgID: org, BorrowerName: borrower, Status: StatusActive, Terms: terms,
		Limit: RUB(amount), Rate: rate, Available: RUB(amount),
		TotalDisbursed: RUB(0), Principal: RUB(0), Interest: RUB(0),
		OverduePrincipal: RUB(0), OverdueInterest: RUB(0),
		Securities: []Security{}, OpenedAt: now.UTC(),
		Maturity: Day(MonthDate(anchor, months)), AsOf: Day(now), Version: 1,
	}, Schedule: []Schedule{}, Tranches: []Request{}, Repayments: []Request{}, Transactions: []Posting{}}
	for m := 1; m <= months; m++ {
		s.Schedule = append(s.Schedule, Schedule{ID: uuid.New(), Due: Day(MonthDate(anchor, m)), PrincipalDue: RUB(0), InterestDue: RUB(0), PrincipalPaid: RUB(0), InterestPaid: RUB(0), Status: StatusPlanned})
	}
	if terms.Mode == ModeSingle {
		s.Tranches = append(s.Tranches, Request{ID: uuid.New(), LoanID: s.Loan.ID, Amount: RUB(amount), Status: StatusPending, RequestedAt: now.UTC()})
	}
	s.Refresh(Day(now))
	return s, nil
}

func (s *State) Reserved() int64 {
	var v int64
	for _, r := range s.Tranches {
		if r.Status == StatusPending {
			v += r.Amount.Amount
		}
	}
	return v
}

func (s *State) Secured() bool {
	for _, req := range s.Loan.Terms.SecurityRequirements {
		ok := false
		for _, item := range s.Loan.Securities {
			if item.Kind == req.Kind && item.Status == StatusVerified && (req.Coverage == nil || (item.Coverage != nil && item.Coverage.Amount >= req.Coverage.Amount)) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func (s *State) posting(kind string, p, i int64, date string, now time.Time, request *uuid.UUID) error {
	amount, e := Add(p, i)
	if e != nil {
		return e
	}
	s.Transactions = append(s.Transactions, Posting{ID: uuid.New(), LoanID: s.Loan.ID, Kind: kind, Amount: RUB(amount), Principal: RUB(p), Interest: RUB(i), Date: date, PostedAt: now.UTC(), RequestID: request})
	return nil
}

func (s *State) Refresh(today string) {
	l := &s.Loan
	l.OverduePrincipal = RUB(0)
	l.OverdueInterest = RUB(0)
	l.NextPayment = nil
	for k := range s.Schedule {
		r := &s.Schedule[k]
		p, i := r.PrincipalDue.Amount-r.PrincipalPaid.Amount, r.InterestDue.Amount-r.InterestPaid.Amount
		r.Status = StatusPlanned
		switch {
		case r.Due < today && p+i > 0:
			r.Status = StatusOverdue
			l.OverduePrincipal.Amount += p
			l.OverdueInterest.Amount += i
		case p+i == 0 && r.Due <= today:
			r.Status = "PAID"
		case r.PrincipalPaid.Amount+r.InterestPaid.Amount > 0:
			r.Status = "PARTIALLY_PAID"
		}
		if l.NextPayment == nil && p+i > 0 {
			copyRow := *r
			l.NextPayment = &copyRow
		}
	}
	pending := s.Reserved()
	pendingPayments := false
	for _, r := range s.Repayments {
		if r.Status == StatusPending {
			pendingPayments = true
		}
	}
	l.Status = StatusActive
	closedDraw := l.Terms.Mode == ModeSingle && (l.TotalDisbursed.Amount > 0 || today > l.Maturity) || l.Terms.Deadline != nil && today > *l.Terms.Deadline
	if l.OverduePrincipal.Amount+l.OverdueInterest.Amount > 0 {
		l.Status = StatusOverdue
	} else if l.Principal.Amount == 0 && l.Interest.Amount == 0 {
		if closedDraw && pending == 0 && !pendingPayments {
			l.Status = StatusClosed
		} else if l.TotalDisbursed.Amount > 0 && !closedDraw {
			l.Status = StatusRepaid
		}
	}
	l.Available = RUB(l.Limit.Amount - l.TotalDisbursed.Amount - pending)
	if closedDraw || l.Status == StatusClosed {
		l.Available = RUB(0)
	}
}
func (s *State) String() string { return fmt.Sprintf("loan %s v%d", s.Loan.ID, s.Loan.Version) }
