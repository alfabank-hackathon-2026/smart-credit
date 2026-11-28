package loanrepository

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/events/publicstate"
	servicing "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/loan"
)

func (r *Repository) LoadSigned(ctx context.Context, app uuid.UUID) (servicing.SignedOffer, error) {
	var offer servicing.SignedOffer
	var raw []byte
	err := r.q(ctx).QueryRow(ctx, `SELECT c.loan_id,c.org_id,c.company_name,o.amount_kopecks,o.term_months,o.rate_bps,o.credit_terms
 FROM cases c JOIN offers o ON o.case_id=c.id AND o.status='SIGNED' WHERE c.id=$1`, app).Scan(&offer.LoanID, &offer.OrgID, &offer.Borrower, &offer.Amount, &offer.Months, &offer.Rate, &raw)
	if err != nil {
		return offer, err
	}
	offer.Terms = domain.SingleTerms()
	if len(raw) > 0 {
		err = json.Unmarshal(raw, &offer.Terms)
	}
	return offer, err
}

func (r *Repository) Create(ctx context.Context, s *domain.State, correlation string) error {
	body, err := json.Marshal(s)
	if err != nil {
		return err
	}
	l := s.Loan
	query, args, err := sql.Insert("loans").Columns(
		"id",
		"application_id",
		"org_id",
		"version",
		"state",
		"limit_amount",
		"total_disbursed",
		"reserved_amount",
		"principal_outstanding",
		"accrued_interest",
		"as_of_date",
	).Values(l.ID, l.ApplicationID, l.OrgID, 1, body, l.Limit.Amount, 0, s.Reserved(), 0, 0, l.AsOf).ToSql()
	if err != nil {
		return err
	}
	if _, err = r.q(ctx).Exec(ctx, query, args...); err != nil {
		return err
	}
	query, args, err = sql.Update("cases").Set("loan_id", l.ID).Where(sq.Eq{"id": l.ApplicationID}).ToSql()
	if err != nil {
		return err
	}
	if _, err = r.q(ctx).Exec(ctx, query, args...); err != nil {
		return err
	}
	return r.Save(ctx, s, "OPEN_LOAN", uuid.Nil, correlation)
}

func (r *Repository) ClaimPending(ctx context.Context) (uuid.UUID, error) {
	var id uuid.UUID
	err := r.q(ctx).QueryRow(ctx, `SELECT c.id FROM cases c WHERE c.status='SIGNING' AND c.loan_id IS NULL
 AND EXISTS(SELECT 1 FROM offers o WHERE o.case_id=c.id AND o.status='SIGNED')
 ORDER BY c.created_at,c.id FOR UPDATE OF c SKIP LOCKED LIMIT 1`).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil
	}
	return id, err
}

func (r *Repository) PublishOpened(ctx context.Context, app uuid.UUID) error {
	var version int64
	if err := r.q(ctx).QueryRow(ctx, "UPDATE cases SET version=version+1,audit_version=audit_version+1,updated_at=now() WHERE id=$1 RETURNING version", app).Scan(&version); err != nil {
		return err
	}
	if _, err := r.q(ctx).Exec(ctx, `INSERT INTO audit_log(id,case_id,case_version,action,actor_type,reason) VALUES($1,$2,$3,'LOAN_OPENED','SYSTEM','Создан обслуживаемый кредит')`, uuid.New(), app, version); err != nil {
		return err
	}
	now, err := r.Now(ctx)
	if err != nil {
		return err
	}
	event := uuid.New()
	payload, err := publicstate.Signing(event, app, version, now)
	if err != nil {
		return err
	}
	_, err = publicstate.Publish(ctx, r.q(ctx), event, app.String(), version, payload)
	return err
}

// ReopenUnfunded applies a newly signed replacement offer only before any money
// has been disbursed. The old offer, requests, postings and audit remain history.
func (r *Repository) ReopenUnfunded(ctx context.Context, app uuid.UUID, offer servicing.SignedOffer, now time.Time, correlation string) (uuid.UUID, error) {
	old, err := r.Load(ctx, *offer.LoanID, true)
	if err != nil {
		return uuid.Nil, err
	}
	if old.Loan.TotalDisbursed.Amount != 0 || offer.Terms.ScheduleDate == "" || reflect.DeepEqual(old.Loan.Terms, offer.Terms) {
		return old.Loan.ID, nil
	}
	if old.Loan.Principal.Amount != 0 || old.Loan.Interest.Amount != 0 || old.Unbilled != 0 {
		return uuid.Nil, domain.Conflict("Нельзя заменить условия кредита с задолженностью")
	}
	next, err := domain.New(app, offer.OrgID, offer.Borrower, offer.Amount, offer.Months, offer.Rate, offer.Terms, now)
	if err != nil {
		return uuid.Nil, err
	}
	next.Loan.ID = old.Loan.ID
	next.Loan.Version = old.Loan.Version + 1
	next.Loan.Securities = old.Loan.Securities
	for i := range next.Tranches {
		next.Tranches[i].LoanID = old.Loan.ID
	}
	for i := range old.Tranches {
		if old.Tranches[i].Status == domain.StatusPending {
			old.Tranches[i].Reject("Заменено новым предложением, подписанным клиентом", now)
		}
	}
	next.Tranches = append(old.Tranches, next.Tranches...)
	next.Transactions = old.Transactions
	next.Repayments = old.Repayments
	// These rows never contained disbursed principal or a payment. Their original
	// agreed amounts remain in offers.credit_terms.payment_schedule.
	if _, err = r.q(ctx).Exec(ctx, `DELETE FROM loan_schedule WHERE loan_id=$1 AND principal_due=0 AND interest_due=0 AND principal_paid=0 AND interest_paid=0`, old.Loan.ID); err != nil {
		return uuid.Nil, err
	}
	if _, err = r.q(ctx).Exec(ctx, `UPDATE loans SET limit_amount=$2,reserved_amount=$3 WHERE id=$1`, old.Loan.ID, offer.Amount, next.Reserved()); err != nil {
		return uuid.Nil, err
	}
	if err = r.Save(ctx, next, "REOPEN_UNFUNDED_AFTER_CLIENT_SIGNATURE", uuid.Nil, correlation); err != nil {
		return uuid.Nil, err
	}
	return next.Loan.ID, nil
}
