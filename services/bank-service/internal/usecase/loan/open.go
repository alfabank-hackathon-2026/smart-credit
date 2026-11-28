package loan

import (
	"context"
	"time"

	"github.com/google/uuid"

	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
)

type SignedOffer struct {
	LoanID       *uuid.UUID
	OrgID        uuid.UUID
	Borrower     string
	Amount       int64
	Months, Rate int
	Terms        domain.Terms
}
type OpeningRepository interface {
	LoadSigned(context.Context, uuid.UUID) (SignedOffer, error)
	Securities(context.Context, uuid.UUID) ([]domain.Security, error)
	Create(context.Context, *domain.State, string) error
	ReopenUnfunded(context.Context, uuid.UUID, SignedOffer, time.Time, string) (uuid.UUID, error)
}

// OpenSigned participates in the surrounding contract-signing transaction.
func OpenSigned(ctx context.Context, r OpeningRepository, app uuid.UUID, now time.Time, correlation string) (uuid.UUID, error) {
	offer, e := r.LoadSigned(ctx, app)
	if e != nil {
		return uuid.Nil, e
	}
	if offer.LoanID != nil {
		return r.ReopenUnfunded(ctx, app, offer, now, correlation)
	}
	s, e := domain.New(app, offer.OrgID, offer.Borrower, offer.Amount, offer.Months, offer.Rate, offer.Terms, now)
	if e != nil {
		return uuid.Nil, e
	}
	s.Loan.Securities, e = r.Securities(ctx, app)
	if e != nil {
		return uuid.Nil, e
	}
	if e = r.Create(ctx, s, correlation); e != nil {
		return uuid.Nil, e
	}
	return s.Loan.ID, nil
}

type PendingOpeningRepository interface {
	OpeningRepository
	Now(context.Context) (time.Time, error)
	ClaimPending(context.Context) (uuid.UUID, error)
	PublishOpened(context.Context, uuid.UUID) error
}

// OpenPending recovers signatures committed by an older bank runtime before Loan existed.
func OpenPending(ctx context.Context, r PendingOpeningRepository, tx TransactionManager) (bool, error) {
	var opened bool
	err := tx.WithinTransaction(ctx, func(ctx context.Context) error {
		app, err := r.ClaimPending(ctx)
		if err != nil || app == uuid.Nil {
			return err
		}
		now, err := r.Now(ctx)
		if err != nil {
			return err
		}
		if _, err = OpenSigned(ctx, r, app, now, app.String()); err != nil {
			return err
		}
		if err = r.PublishOpened(ctx, app); err != nil {
			return err
		}
		opened = true
		return nil
	})
	return opened, err
}
