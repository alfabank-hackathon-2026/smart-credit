package loan

import (
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/creditcalc"
)

// CatchUp processes each UTC date before any operation can change today's principal.
func (s *State) CatchUp(now time.Time) error {
	last, e := ParseDay(s.Loan.AsOf)
	if e != nil {
		return e
	}
	today := Day(now)
	for date := last.AddDate(0, 0, 1); Day(date) <= today; date = date.AddDate(0, 0, 1) {
		day := Day(date)
		interest, err := DailyInterest(s.Loan.Principal.Amount, s.Loan.Rate)
		if err != nil {
			return err
		}
		total, err := Add(s.Loan.Interest.Amount, interest)
		if err != nil {
			return err
		}
		s.Loan.Interest = RUB(total)
		s.Unbilled += interest
		if err = s.posting("INTEREST_ACCRUAL", 0, interest, day, now, nil); err != nil {
			return err
		}
		// Forecast becomes the actual obligation only on its due date.
		for k := range s.Schedule {
			row := &s.Schedule[k]
			if row.Due == day {
				row.InterestDue = RUB(s.Unbilled)
				s.Unbilled = 0
			} else if k == len(s.Schedule)-1 && day > row.Due {
				row.InterestDue.Amount += s.Unbilled
				s.Unbilled = 0
			}
		}
		s.Loan.AsOf = day
	}
	if s.Loan.Terms.Deadline != nil && today > *s.Loan.Terms.Deadline {
		for k := range s.Tranches {
			if s.Tranches[k].Status == StatusPending {
				s.Tranches[k].Reject("Срок выборки завершён", now)
			}
		}
	}
	if s.Loan.Terms.ScheduleDate != "" && len(s.Schedule) > 0 && today >= s.Schedule[0].Due && s.Loan.TotalDisbursed.Amount == 0 {
		for k := range s.Tranches {
			if s.Tranches[k].Status == StatusPending {
				s.Tranches[k].Reject("Даты согласованного графика прошли. Кредит не выдан; обратитесь в банк за новым предложением.", now)
			}
		}
	}
	if s.Loan.Terms.Mode == ModeSingle && today > s.Loan.Maturity {
		for k := range s.Tranches {
			if s.Tranches[k].Status == StatusPending {
				s.Tranches[k].Reject("Срок кредитного договора завершён", now)
			}
		}
	}
	if e = s.Rebuild(today); e != nil {
		return e
	}
	s.Refresh(today)
	return nil
}

// Rebuild preserves all principal obligations whose date has arrived.
func (s *State) Rebuild(today string) error {
	next := *s
	next.Schedule = slices.Clone(s.Schedule)
	if err := next.rebuild(today); err != nil {
		return err
	}
	s.Schedule = next.Schedule
	return nil
}

func (s *State) rebuild(today string) error {
	var matured int64
	var future []int
	for k, r := range s.Schedule {
		if r.Due <= today {
			matured += r.PrincipalDue.Amount - r.PrincipalPaid.Amount
		} else {
			future = append(future, k)
		}
	}
	remaining := s.Loan.Principal.Amount - matured
	if remaining < 0 {
		return Invalid("INVALID_BALANCE", "Основной долг меньше наступивших обязательств")
	}
	if len(future) == 0 {
		return nil
	}
	previous, e := ParseDay(today)
	if e != nil {
		return e
	}
	dates := make([]time.Time, len(future))
	for n, k := range future {
		due, err := ParseDay(s.Schedule[k].Due)
		if err != nil {
			return err
		}
		dates[n] = due
	}
	rows, err := creditcalc.Project(s.Loan.Principal.Amount, remaining, s.Loan.Rate, s.Unbilled, previous, dates)
	if err != nil {
		return Invalid("AMOUNT_OVERFLOW", "Не удалось построить график")
	}
	for n, k := range future {
		s.Schedule[k].PrincipalDue = RUB(s.Schedule[k].PrincipalPaid.Amount + rows[n].PrincipalKopecks)
		s.Schedule[k].InterestDue = RUB(rows[n].InterestKopecks)
	}
	return nil
}

func (r *Request) Reject(reason string, now time.Time) {
	r.Status = StatusRejected
	r.PublicReason = &reason
	t := now.UTC()
	r.ProcessedAt = &t
}

func (s *State) Request(id uuid.UUID, amount int64, kind string, expected int64, now time.Time) error {
	if id == uuid.Nil || amount <= 0 || amount > MaxMoney {
		return Invalid("INVALID_AMOUNT", "Сумма должна быть положительной и в допустимых пределах")
	}
	requests := &s.Repayments
	if kind == KindTranche {
		requests = &s.Tranches
	} else if kind != KindScheduled && kind != KindEarlyPartial && kind != KindEarlyFull {
		return Invalid("INVALID_KIND", "Неизвестный вид погашения")
	}
	for _, old := range append(append([]Request{}, s.Tranches...), s.Repayments...) {
		if old.ID == id {
			return Conflict("Идентификатор запроса уже использован")
		}
	}
	if len(*requests) >= 100 {
		return Invalid("REQUEST_LIMIT", "Достигнут предел 100 запросов")
	}
	r := Request{ID: id, LoanID: s.Loan.ID, Amount: RUB(amount), Status: StatusPending, RequestedAt: now.UTC()}
	if kind != KindTranche {
		r.Kind = kind
	}
	switch {
	case expected != s.Loan.Version:
		r.Reject("Версия кредита изменилась; создайте новый запрос", now)
	case s.Loan.Status == StatusClosed:
		r.Reject("Кредит закрыт", now)
	case kind == KindTranche:
		switch {
		case s.Loan.Terms.Mode != ModeLine:
			r.Reject("Транши доступны только для кредитной линии", now)
		case s.Loan.Terms.Deadline == nil || Day(now) > *s.Loan.Terms.Deadline:
			r.Reject("Срок выборки завершён", now)
		case amount > s.Loan.Available.Amount:
			r.Reject("Недостаточно доступного лимита с учётом резервов", now)
		case s.Loan.Status == StatusOverdue:
			r.Reject("Выдача при просрочке запрещена", now)
		}
	}
	*requests = append(*requests, r)
	s.Refresh(Day(now))
	return nil
}

// operationState isolates the slices changed by disbursement and repayment.
// Nested request values are replaced, not mutated; terms and securities are read-only.
func (s *State) operationState() State {
	next := *s
	next.Schedule = slices.Clone(s.Schedule)
	next.Tranches = slices.Clone(s.Tranches)
	next.Repayments = slices.Clone(s.Repayments)
	next.Transactions = slices.Clone(s.Transactions)
	return next
}

// Disburse commits only a fully calculated operation, preserving prior catch-up on failure.
func (s *State) Disburse(id uuid.UUID, now time.Time) error {
	next := s.operationState()
	if err := next.disburse(id, now); err != nil {
		return err
	}
	*s = next
	return nil
}

func (s *State) disburse(id uuid.UUID, now time.Time) error {
	var r *Request
	for k := range s.Tranches {
		if s.Tranches[k].ID == id {
			r = &s.Tranches[k]
			break
		}
	}
	if r == nil {
		return NotFound()
	}
	if r.Status != StatusPending {
		return Conflict("Запрос уже обработан")
	}
	if !s.Secured() {
		return Invalid("SECURITY_NOT_VERIFIED", "Обязательное обеспечение не проверено")
	}
	if s.Loan.Status == StatusClosed || s.Loan.Status == StatusOverdue {
		return Invalid("DISBURSEMENT_BLOCKED", "Выдача при текущем статусе кредита запрещена")
	}
	if s.Loan.Terms.Deadline != nil && Day(now) > *s.Loan.Terms.Deadline || Day(now) > s.Loan.Maturity {
		return Invalid("DRAWDOWN_EXPIRED", "Срок выдачи завершён")
	}
	if r.Amount.Amount > s.Loan.Limit.Amount-s.Loan.TotalDisbursed.Amount || s.Reserved() > s.Loan.Limit.Amount-s.Loan.TotalDisbursed.Amount {
		return Invalid("LIMIT_EXCEEDED", "Превышен лимит выдач")
	}
	if s.Loan.Terms.ScheduleDate != "" {
		anchor, err := ParseDay(s.Loan.Terms.ScheduleDate)
		if err != nil {
			return err
		}
		if Day(now) < Day(anchor) || !now.Before(MonthDate(anchor, 1)) {
			return Invalid("SCHEDULE_REOFFER_REQUIRED", "Срок выдачи по согласованному графику прошёл; нужны новый график и согласие клиента")
		}
	}
	p, e := Add(s.Loan.Principal.Amount, r.Amount.Amount)
	if e != nil {
		return e
	}
	s.Loan.TotalDisbursed.Amount += r.Amount.Amount
	s.Loan.Principal = RUB(p)
	r.Status = StatusDisbursed
	t := now.UTC()
	r.ProcessedAt = &t
	if e = s.posting("DISBURSEMENT", r.Amount.Amount, 0, Day(now), now, &r.ID); e != nil {
		return e
	}
	if Day(now) == s.Loan.Maturity {
		s.Schedule = append(s.Schedule, Schedule{
			ID: uuid.New(), Due: s.Loan.Maturity,
			PrincipalDue: RUB(r.Amount.Amount), InterestDue: RUB(0),
			PrincipalPaid: RUB(0), InterestPaid: RUB(0), Status: StatusPlanned,
		})
	}
	if e = s.Rebuild(Day(now)); e != nil {
		return e
	}
	if s.Loan.Terms.PaymentLimit != nil {
		for _, row := range s.Schedule {
			if row.PrincipalDue.Amount+row.InterestDue.Amount > *s.Loan.Terms.PaymentLimit {
				return Invalid("PREFERRED_PAYMENT_EXCEEDED", "Платёж превышает максимум клиента")
			}
		}
	}
	s.Refresh(Day(now))
	return nil
}

func (s *State) Repay(id uuid.UUID, now time.Time) error {
	next := s.operationState()
	if err := next.repay(id, now); err != nil {
		return err
	}
	*s = next
	return nil
}

func (s *State) repay(id uuid.UUID, now time.Time) error {
	var r *Request
	for k := range s.Repayments {
		if s.Repayments[k].ID == id {
			r = &s.Repayments[k]
			break
		}
	}
	if r == nil {
		return NotFound()
	}
	if r.Status != StatusPending {
		return Conflict("Платёж уже обработан")
	}
	total, e := Add(s.Loan.Principal.Amount, s.Loan.Interest.Amount)
	if e != nil {
		return e
	}
	amount := r.Amount.Amount
	today := Day(now)
	var due int64
	for _, row := range s.Schedule {
		if row.Due <= today {
			due += row.PrincipalDue.Amount - row.PrincipalPaid.Amount + row.InterestDue.Amount - row.InterestPaid.Amount
		}
	}
	switch {
	case amount <= 0 || amount > total:
		return Invalid("INVALID_REPAYMENT_AMOUNT", "Нулевая сумма или переплата недопустимы")
	case r.Kind == KindEarlyFull && amount != total:
		return Invalid("EARLY_FULL_AMOUNT_CHANGED", "Полная задолженность изменилась; требуется новый запрос на актуальную сумму")
	case r.Kind == KindEarlyPartial && amount >= total:
		return Invalid("INVALID_EARLY_PARTIAL", "Частичное погашение должно быть меньше полного долга")
	case r.Kind == KindScheduled && amount > due:
		return Invalid("SCHEDULED_AMOUNT_EXCEEDED", "Сумма превышает наступившие неоплаченные обязательства")
	}
	left := amount
	var principal, interest int64
	apply := func(overdue, payInterest bool) {
		for k := range s.Schedule {
			row := &s.Schedule[k]
			if row.Due > today || (row.Due < today) != overdue {
				continue
			}
			if payInterest {
				n := min(left, row.InterestDue.Amount-row.InterestPaid.Amount)
				row.InterestPaid.Amount += n
				interest += n
				left -= n
			} else {
				n := min(left, row.PrincipalDue.Amount-row.PrincipalPaid.Amount)
				row.PrincipalPaid.Amount += n
				principal += n
				left -= n
			}
		}
	}
	apply(true, true)
	apply(true, false)
	apply(false, true)
	apply(false, false)
	if r.Kind != KindScheduled {
		n := min(left, s.Unbilled)
		interest += n
		left -= n
		s.Unbilled -= n
		principal += left
		left = 0
	}
	if left != 0 || principal > s.Loan.Principal.Amount || interest > s.Loan.Interest.Amount {
		return Invalid("INVALID_ALLOCATION", "Не удалось распределить платёж")
	}
	s.Loan.Principal.Amount -= principal
	s.Loan.Interest.Amount -= interest
	r.Status = StatusPosted
	p, i := RUB(principal), RUB(interest)
	r.PrincipalApplied = &p
	r.InterestApplied = &i
	t := now.UTC()
	r.ProcessedAt = &t
	if e = s.posting(KindRepayment, principal, interest, today, now, &r.ID); e != nil {
		return e
	}
	if e = s.Rebuild(today); e != nil {
		return e
	}
	s.Refresh(today)
	return nil
}
