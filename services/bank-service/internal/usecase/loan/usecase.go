package loan

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
)

type UseCase struct {
	repository   Repository
	transactions TransactionManager
}

func New(r Repository, t TransactionManager) *UseCase {
	return &UseCase{repository: r, transactions: t}
}

func (u *UseCase) Get(ctx context.Context, id uuid.UUID) (*domain.State, error) {
	var state *domain.State
	err := u.transactions.WithinTransaction(ctx, func(ctx context.Context) error {
		var err error
		state, err = u.repository.Load(ctx, id, true)
		return err
	})
	return state, err
}

func (u *UseCase) List(ctx context.Context) ([]domain.Loan, error) { return u.repository.List(ctx) }
func (u *UseCase) Decide(ctx context.Context, in Decision) (Result, error) {
	if e := validateDecision(in); e != nil {
		return Result{}, e
	}

	// If-Match is deliberately excluded: an authorized replay survives a stale ETag.
	encoded, err := json.Marshal(struct {
		Request         uuid.UUID
		Outcome, Reason string
	}{in.RequestID, in.Outcome, in.Reason})
	if err != nil {
		return Result{}, err
	}
	hash := sha256.Sum256(encoded)
	var result Result
	err = u.transactions.WithinTransaction(ctx, func(ctx context.Context) error {
		s, e := u.repository.Load(ctx, in.LoanID, true)
		if e != nil {
			return e
		}
		requests := &s.Repayments
		if in.Operation == domain.KindTranche {
			requests = &s.Tranches
		}
		found := false
		for _, r := range *requests {
			if r.ID == in.RequestID {
				found = true
			}
		}
		if !found {
			return domain.NotFound()
		}
		operation := in.Operation + ":" + in.RequestID.String()
		body, v, e := u.repository.Replay(ctx, s.Loan.OrgID, in.LoanID, operation, in.Key, hash[:])
		if e != nil {
			return e
		}
		if body != nil {
			result = Result{Body: body, Version: v}
			return nil
		}
		if s.Loan.Version != in.Expected {
			return domain.Conflict("Версия кредита изменилась")
		}
		now, e := u.repository.Now(ctx)
		if e != nil {
			return e
		}
		if e = s.CatchUp(now); e != nil {
			return e
		}
		// Catch-up may itself reject a pending tranche after its deadline.
		requests = &s.Repayments
		if in.Operation == domain.KindTranche {
			requests = &s.Tranches
		}
		index := -1
		for k := range *requests {
			if (*requests)[k].ID == in.RequestID {
				index = k
			}
		}
		r := &(*requests)[index]
		switch {
		case r.Status != domain.StatusPending:
			if r.Status != domain.StatusRejected || r.ProcessedAt == nil || !r.ProcessedAt.Equal(now) {
				return domain.Conflict("Запрос уже обработан")
			}
		case in.Outcome == domain.DecisionReject:
			r.Reject(in.Reason, now)
		default:
			if in.Operation == domain.KindTranche {
				e = s.Disburse(in.RequestID, now)
			} else {
				e = s.Repay(in.RequestID, now)
			}
			// A successful operation replaces the request slice with its calculated copy.
			r = &(*requests)[index]
			if e != nil {
				var rule *domain.Error
				if !errors.As(e, &rule) || rule.Status != 422 {
					return e
				}
				r.Reject(rule.Message, now)
			}
		}
		s.Refresh(domain.Day(now))
		s.Loan.Version++
		if e = u.repository.Save(ctx, s, "DECIDE_"+in.Operation, in.ActorID, in.Key.String()); e != nil {
			return e
		}
		body, e = json.Marshal(r)
		if e != nil {
			return e
		}
		result = Result{Body: body, Version: s.Loan.Version}
		return u.repository.Remember(ctx, s.Loan.OrgID, in.LoanID, operation, in.Key, hash[:], body, s.Loan.Version)
	})
	return result, err
}

func (u *UseCase) Receive(ctx context.Context, in Command) (bool, error) {
	var applied bool
	err := u.transactions.WithinTransaction(ctx, func(ctx context.Context) error {
		s, e := u.repository.Load(ctx, in.LoanID, true)
		if e != nil {
			return e
		}
		if s.Loan.OrgID != in.OrgID {
			return domain.NotFound()
		}
		duplicate, e := u.repository.ProcessEvent(ctx, in.EventID, in.LoanID, in.CommandVersion, in.Fingerprint)
		if e != nil {
			return e
		}
		if duplicate {
			return nil
		}
		now, e := u.repository.Now(ctx)
		if e != nil {
			return e
		}
		for _, old := range append(append([]domain.Request{}, s.Tranches...), s.Repayments...) {
			if old.ID == in.RequestID {
				kind := old.Kind
				if kind == "" {
					kind = domain.KindTranche
				}
				if kind != in.Kind || old.Amount.Amount != in.Amount {
					return domain.Conflict("request_id уже использован с другим содержимым")
				}
				return nil
			}
		}
		if e = s.CatchUp(now); e != nil {
			return e
		}
		if e = s.Request(in.RequestID, in.Amount, in.Kind, in.Expected, now); e != nil {
			return e
		}
		s.Loan.Version++
		if e = u.repository.Save(ctx, s, "REQUEST_"+in.Kind, uuid.Nil, in.Correlation); e != nil {
			return e
		}
		applied = true
		return nil
	})
	return applied, err
}

// Tick runs under the same loan lock as Kafka commands and analyst decisions.
func (u *UseCase) Tick(ctx context.Context, id uuid.UUID) error {
	return u.transactions.WithinTransaction(ctx, func(ctx context.Context) error {
		s, e := u.repository.Load(ctx, id, true)
		if e != nil {
			return e
		}
		now, e := u.repository.Now(ctx)
		if e != nil {
			return e
		}
		old, e := json.Marshal(s)
		if e != nil {
			return e
		}
		if e = s.CatchUp(now); e != nil {
			return e
		}
		if s.Loan.Terms.Mode == domain.ModeSingle && s.Secured() {
			for _, r := range s.Tranches {
				if r.Status == domain.StatusPending {
					if e = s.Disburse(r.ID, now); e != nil {
						var rule *domain.Error
						if !errors.As(e, &rule) || rule.Status != 422 {
							return e
						}
					}
				}
			}
		}
		next, e := json.Marshal(s)
		if e != nil {
			return e
		}
		if string(old) == string(next) {
			return nil
		}
		s.Loan.Version++
		return u.repository.Save(ctx, s, "DAILY_SERVICING", uuid.Nil, id.String())
	})
}

func validateDecision(in Decision) error {
	if in.ActorID == uuid.Nil {
		return &domain.Error{Code: "FORBIDDEN", Message: "Требуется роль сотрудника", Status: 403}
	}
	if in.Key == uuid.Nil || in.Expected < 1 || (in.Operation != domain.KindTranche && in.Operation != domain.KindRepayment) {
		return domain.Invalid("INVALID_COMMAND", "Некорректная команда")
	}
	allowed := in.Outcome == domain.DecisionReject
	if in.Operation == domain.KindTranche {
		allowed = allowed || in.Outcome == domain.DecisionApprove
	} else {
		allowed = allowed || in.Outcome == domain.DecisionConfirm
	}
	if !allowed {
		return domain.Invalid("INVALID_OUTCOME", "Некорректное решение")
	}

	if utf8.RuneCountInString(in.Reason) > 500 || in.Outcome == domain.DecisionReject && strings.TrimSpace(in.Reason) == "" {
		return domain.Invalid("PUBLIC_REASON_REQUIRED", "Укажите публичную причину отказа до 500 символов")
	}
	return nil
}
