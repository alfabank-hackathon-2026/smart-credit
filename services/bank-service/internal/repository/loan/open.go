package loanrepository

import (
	"context"
	"encoding/json"
	"errors"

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
