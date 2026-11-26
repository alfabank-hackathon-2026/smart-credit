package disbursementrepository

import (
	"context"
	"errors"

	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
	loanrepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/loan"
	servicing "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/loan"
)

type Repository struct {
	loans        *loanrepository.Repository
	useCase      *servicing.UseCase
	transactions *transaction.Manager
}

func New(db transaction.Queryer, transactions *transaction.Manager) *Repository {
	r := loanrepository.New(db)
	return &Repository{loans: r, useCase: servicing.New(r, transactions), transactions: transactions}
}

func (r *Repository) RunOnce(ctx context.Context) (bool, error) {
	if _, err := servicing.OpenPending(ctx, r.loans, r.transactions); err != nil {
		return false, err
	}
	loans, e := r.loans.List(ctx)
	if e != nil {
		return false, e
	}
	var failures error
	for _, l := range loans {
		if l.Status != "CLOSED" {
			if e = r.useCase.Tick(ctx, l.ID); e != nil {
				failures = errors.Join(failures, e)
			}
		}
	}
	return len(loans) > 0, failures
}
