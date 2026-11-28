package loanrepository

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerevents"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/events/loanstate"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/events/publicstate"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
	assessmentrepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/assessment"
)

var sql = sq.StatementBuilder.PlaceholderFormat(sq.Dollar)

type Repository struct{ db transaction.Queryer }

func New(db transaction.Queryer) *Repository { return &Repository{db: db} }
func (r *Repository) q(ctx context.Context) transaction.Queryer {
	return transaction.QueryerFromContext(ctx, r.db)
}

func (r *Repository) Load(ctx context.Context, id uuid.UUID, lock bool) (*domain.State, error) {
	query := sql.Select("state").From("loans").Where(sq.Eq{"id": id})
	if lock {
		query = query.Suffix("FOR UPDATE")
	}
	q, args, e := query.ToSql()
	if e != nil {
		return nil, e
	}
	var body []byte
	e = r.q(ctx).QueryRow(ctx, q, args...).Scan(&body)
	if errors.Is(e, pgx.ErrNoRows) {
		return nil, domain.NotFound()
	}
	if e != nil {
		return nil, e
	}
	var s domain.State
	if e = json.Unmarshal(body, &s); e != nil {
		return nil, e
	}
	// Security is owned by the application; load its current reviewed state under the loan lock.
	s.Loan.Securities, e = r.Securities(ctx, s.Loan.ApplicationID)
	return &s, e
}

func (r *Repository) Securities(ctx context.Context, app uuid.UUID) ([]domain.Security, error) {
	q, args, e := sql.Select("id", "submission", "status", "public_reason").From("application_securities").Where(sq.Eq{"application_id": app}).OrderBy("position", "id").ToSql()
	if e != nil {
		return nil, e
	}
	rows, e := r.q(ctx).Query(ctx, q, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []domain.Security{}
	for rows.Next() {
		var item domain.Security
		var b []byte
		var id uuid.UUID
		var status string
		var reason *string
		if e = rows.Scan(&id, &b, &status, &reason); e != nil {
			return nil, e
		}
		if e = json.Unmarshal(b, &item); e != nil {
			return nil, e
		}
		item.ID = id
		item.Status = status
		item.PublicReason = reason
		out = append(out, item)
	}
	return out, rows.Err()
}

func (r *Repository) List(ctx context.Context) ([]domain.Loan, error) {
	q, args, e := sql.Select("state->'loan'").From("loans").OrderBy("created_at", "id").ToSql()
	if e != nil {
		return nil, e
	}
	rows, e := r.q(ctx).Query(ctx, q, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []domain.Loan{}
	for rows.Next() {
		var b []byte
		var l domain.Loan
		if e = rows.Scan(&b); e != nil {
			return nil, e
		}
		if e = json.Unmarshal(b, &l); e != nil {
			return nil, e
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (r *Repository) Now(ctx context.Context) (time.Time, error) {
	var t time.Time
	e := r.q(ctx).QueryRow(ctx, "SELECT transaction_timestamp()").Scan(&t)
	return t.UTC(), e
}

func (r *Repository) Save(ctx context.Context, s *domain.State, action string, actor uuid.UUID, correlation string) error {
	now, e := r.Now(ctx)
	if e != nil {
		return e
	}
	eventID := uuid.New()
	payload, e := loanstate.Encode(eventID, s, correlation, now)
	if e != nil {
		return e
	}
	b, e := json.Marshal(s)
	if e != nil {
		return e
	}
	l := s.Loan
	expected := l.Version - 1
	if action == "OPEN_LOAN" {
		expected = l.Version
	}
	q, args, e := sql.Update("loans").SetMap(map[string]any{
		"state": b, "version": l.Version, "limit_amount": l.Limit.Amount,
		"total_disbursed": l.TotalDisbursed.Amount, "reserved_amount": s.Reserved(),
		"principal_outstanding": l.Principal.Amount, "accrued_interest": l.Interest.Amount,
		"as_of_date": l.AsOf,
	}).Where(sq.Eq{"id": l.ID, "version": expected}).ToSql()
	if e != nil {
		return e
	}
	tag, e := r.q(ctx).Exec(ctx, q, args...)
	if e != nil {
		return e
	}
	if tag.RowsAffected() != 1 {
		return domain.Conflict("Версия кредита изменилась")
	}
	if e = r.saveRows(ctx, s); e != nil {
		return e
	}

	var actorValue any
	if actor != uuid.Nil {
		actorValue = actor
	}
	q, args, e = sql.Insert("loan_audit").Columns("id", "loan_id", "version", "action", "actor_id", "correlation_id").Values(uuid.New(), l.ID, l.Version, action, actorValue, correlation).ToSql()
	if e != nil {
		return e
	}
	if _, e = r.q(ctx).Exec(ctx, q, args...); e != nil {
		return e
	}
	if l.TotalDisbursed.Amount == 0 && l.Terms.ScheduleDate != "" && len(s.Schedule) > 0 && s.Schedule[0].Due <= domain.Day(now) {
		var version int64
		var offer uuid.UUID
		err := r.q(ctx).QueryRow(ctx, `SELECT c.version,o.id FROM cases c JOIN offers o ON o.case_id=c.id AND o.status='SIGNED' WHERE c.id=$1 AND c.status='SIGNING' FOR UPDATE OF c SKIP LOCKED`, l.ApplicationID).Scan(&version, &offer)
		if err == nil {
			if err = assessmentrepository.RequireScheduleReview(ctx, r.q(ctx), l.ApplicationID, offer, version, now); err != nil {
				return err
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	if l.TotalDisbursed.Amount > 0 {
		var version int64
		e = r.q(ctx).QueryRow(ctx, `UPDATE cases SET status='DISBURSED',version=version+1,audit_version=audit_version+1,next_run_at=NULL,updated_at=now() WHERE id=$1 AND status='SIGNING' RETURNING version`, l.ApplicationID).Scan(&version)
		if e != nil && !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		if e == nil {
			appEvent := uuid.New()
			appPayload, encodeErr := publicstate.Disbursed(appEvent, l.ApplicationID, version, now)
			if encodeErr != nil {
				return encodeErr
			}
			if _, e = r.q(ctx).Exec(ctx, `INSERT INTO audit_log(id,case_id,case_version,action,actor_type,reason) VALUES($1,$2,$3,'LOAN_DISBURSED','SYSTEM','Выдача проведена')`, uuid.New(), l.ApplicationID, version); e != nil {
				return e
			}
			if _, e = publicstate.Publish(ctx, r.q(ctx), appEvent, l.ApplicationID.String(), version, appPayload); e != nil {
				return e
			}
		}
	}
	traceparent, tracestate := telemetry.TraceHeaders(ctx)
	q, args, e = sql.Insert("loan_outbox").Columns("event_id", "aggregate_id", "aggregate_version", "payload", "traceparent", "tracestate").Values(eventID, l.ID.String(), l.Version, payload, traceparent, tracestate).ToSql()
	if e != nil {
		return e
	}
	_, e = r.q(ctx).Exec(ctx, q, args...)
	return e
}

func (r *Repository) Replay(ctx context.Context, org, resource uuid.UUID, operation string, key uuid.UUID, hash []byte) ([]byte, int64, error) {
	q, args, e := sql.Select("fingerprint", "response", "version").From("loan_idempotency").Where(sq.Eq{"org_id": org, "resource_id": resource, "operation": operation, "key": key}).ToSql()
	if e != nil {
		return nil, 0, e
	}
	var old, body []byte
	var v int64
	e = r.q(ctx).QueryRow(ctx, q, args...).Scan(&old, &body, &v)
	if errors.Is(e, pgx.ErrNoRows) {
		return nil, 0, nil
	}
	if e != nil {
		return nil, 0, e
	}
	if !bytes.Equal(old, hash) {
		return nil, 0, &domain.Error{Code: "IDEMPOTENCY_CONFLICT", Message: "Ключ уже использован с другим телом", Status: 409}
	}
	return body, v, nil
}

func (r *Repository) Remember(ctx context.Context, org, resource uuid.UUID, operation string, key uuid.UUID, hash, body []byte, v int64) error {
	q, args, e := sql.Insert("loan_idempotency").Columns("org_id", "resource_id", "operation", "key", "fingerprint", "response", "version").Values(org, resource, operation, key, hash, body, v).ToSql()
	if e != nil {
		return e
	}
	_, e = r.q(ctx).Exec(ctx, q, args...)
	return e
}

func (r *Repository) ProcessEvent(ctx context.Context, event, id uuid.UUID, version int64, hash []byte) (bool, error) {
	q, args, e := sql.Select("event_id", "fingerprint").From("loan_processed_events").Where(sq.Or{sq.Eq{"event_id": event}, sq.Eq{"loan_id": id, "command_version": version}}).ToSql()
	if e != nil {
		return false, e
	}
	var old uuid.UUID
	var oldHash []byte
	e = r.q(ctx).QueryRow(ctx, q, args...).Scan(&old, &oldHash)
	if e == nil {
		if old != event || !bytes.Equal(hash, oldHash) {
			return false, domain.Conflict("Конфликт идентичности события")
		}
		return true, nil
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return false, e
	}
	q, args, e = sql.Insert("loan_processed_events").Columns("event_id", "loan_id", "command_version", "fingerprint").Values(event, id, version, hash).ToSql()
	if e != nil {
		return false, e
	}
	_, e = r.q(ctx).Exec(ctx, q, args...)
	return false, e
}

func (r *Repository) saveRows(ctx context.Context, s *domain.State) error {
	l := s.Loan
	for _, request := range append(append([]domain.Request{}, s.Tranches...), s.Repayments...) {
		kind := request.Kind
		if kind == "" {
			kind = domain.KindTranche
		}
		var p, i int64
		if request.PrincipalApplied != nil {
			p = request.PrincipalApplied.Amount
		}
		if request.InterestApplied != nil {
			i = request.InterestApplied.Amount
		}
		q, args, e := sql.Insert("loan_requests").Columns(
			"id",
			"loan_id",
			"kind",
			"amount",
			"status",
			"principal_applied",
			"interest_applied",
			"public_reason",
			"requested_at",
			"processed_at",
		).Values(
			request.ID,
			l.ID,
			kind,
			request.Amount.Amount,
			request.Status,
			p,
			i,
			request.PublicReason,
			request.RequestedAt,
			request.ProcessedAt,
		).Suffix("ON CONFLICT (id) DO UPDATE SET status=EXCLUDED.status,principal_applied=EXCLUDED.principal_applied,interest_applied=EXCLUDED.interest_applied,public_reason=EXCLUDED.public_reason,processed_at=EXCLUDED.processed_at WHERE loan_requests.loan_id=EXCLUDED.loan_id").ToSql()
		if e != nil {
			return e
		}
		if _, e = r.q(ctx).Exec(ctx, q, args...); e != nil {
			return e
		}
	}
	for _, row := range s.Schedule {
		q, args, e := sql.Insert("loan_schedule").Columns("id", "loan_id", "due_date", "principal_due", "interest_due", "principal_paid", "interest_paid").Values(row.ID, l.ID, row.Due, row.PrincipalDue.Amount, row.InterestDue.Amount, row.PrincipalPaid.Amount, row.InterestPaid.Amount).Suffix("ON CONFLICT (id) DO UPDATE SET principal_due=EXCLUDED.principal_due,interest_due=EXCLUDED.interest_due,principal_paid=EXCLUDED.principal_paid,interest_paid=EXCLUDED.interest_paid WHERE loan_schedule.loan_id=EXCLUDED.loan_id").ToSql()
		if e != nil {
			return e
		}
		if _, e = r.q(ctx).Exec(ctx, q, args...); e != nil {
			return e
		}
	}
	for _, p := range s.Transactions {
		q, args, e := sql.Insert("loan_transactions").Columns("id", "loan_id", "kind", "amount", "principal_component", "interest_component", "business_date", "posted_at", "request_id").Values(p.ID, l.ID, p.Kind, p.Amount.Amount, p.Principal.Amount, p.Interest.Amount, p.Date, p.PostedAt, p.RequestID).Suffix("ON CONFLICT (id) DO NOTHING").ToSql()
		if e != nil {
			return e
		}
		tag, e := r.q(ctx).Exec(ctx, q, args...)
		if e != nil {
			return e
		}
		if tag.RowsAffected() == 1 && p.Kind == "DISBURSEMENT" {
			var attributed bool
			if e = r.q(ctx).QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM bank_partner_attributions WHERE application_id=$1)`, l.ApplicationID).Scan(&attributed); e != nil {
				return e
			}
			if attributed {
				event := &partnerpb.PartnerEvent{EventId: uuid.NewSHA1(uuid.NameSpaceOID, []byte("bank:posting:"+p.ID.String())).String(), AggregateId: l.ID.String(), AggregateVersion: l.Version, OccurredAt: timestamppb.New(p.PostedAt), CorrelationId: l.ApplicationID.String(), Payload: &partnerpb.PartnerEvent_DisbursementPosted{DisbursementPosted: &partnerpb.DisbursementPosted{ApplicationId: l.ApplicationID.String(), LoanId: l.ID.String(), PostingId: p.ID.String(), Amount: &commonpb.Money{AmountKopecks: p.Amount.Amount, Currency: "RUB"}, BusinessDate: p.Date}}}
				if e = partnerevents.Enqueue(ctx, r.q(ctx), "partner.settlements.bank", event); e != nil {
					return e
				}
			}
		}
	}
	return nil
}
