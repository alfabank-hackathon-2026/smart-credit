package assessmentrepository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/events/publicstate"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
)

// RequireScheduleReview preserves the attempted offer and signature in history,
// and makes a fresh assessment and explicit client agreement possible.
func RequireScheduleReview(ctx context.Context, q transaction.Queryer, app, offer uuid.UUID, version int64, now time.Time) error {
	result, err := q.Exec(ctx, `UPDATE cases SET status='MANUAL_REVIEW',recommendation='MANUAL_REVIEW',public_reason=$3,
 version=version+1,audit_version=audit_version+1,next_run_at=NULL,lease_until=NULL,updated_at=$4
 WHERE id=$1 AND version=$2 AND (loan_id IS NULL OR EXISTS(SELECT 1 FROM loans l WHERE l.id=cases.loan_id AND l.total_disbursed=0 AND l.principal_outstanding=0 AND l.accrued_interest=0))`, app, version, "Нужен новый график платежей. Банк пересчитает условия и направит новое предложение для вашего согласия.", now)
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		return errors.New("schedule review version conflict")
	}
	if _, err = q.Exec(ctx, `UPDATE offers SET status='EXPIRED' WHERE id=$1 AND case_id=$2`, offer, app); err != nil {
		return err
	}
	if _, err = q.Exec(ctx, `INSERT INTO audit_log(id,case_id,case_version,action,actor_type,reason,details)
 VALUES($1,$2,$3,'SCHEDULE_REOFFER_REQUIRED','SYSTEM','Нужен новый график и согласие клиента',jsonb_build_object('offer_id',$4::text))`, uuid.New(), app, version+1, offer); err != nil {
		return err
	}
	event := uuid.New()
	payload, err := publicstate.ScheduleReview(event, app, version+1, now)
	if err != nil {
		return err
	}
	_, err = publicstate.Publish(ctx, q, event, app.String(), version+1, payload)
	return err
}
