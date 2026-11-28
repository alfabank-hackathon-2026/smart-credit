package receiverepository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/events/publicstate"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
	assessmentrepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/assessment"
	loanrepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/loan"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/receive"
	servicing "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/loan"
)

const (
	demoDisbursementDelay  = 3 * time.Second
	maxFutureSignatureSkew = 5 * time.Minute
)

func (r *Repository) applyContractSigned(ctx context.Context, q transaction.Queryer, input receive.Input) (bool, error) {
	var status string
	var caseVersion, clientEventVersion int64
	var clientUserID uuid.UUID
	err := q.QueryRow(
		ctx,
		selectCaseForOfferQuery,
		input.ApplicationID,
	).Scan(&status, &caseVersion, &clientEventVersion, &clientUserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrSigningConflict
	}
	if err != nil {
		return false, fmt.Errorf("lock case for signing: %w", err)
	}
	if status != statusOfferAccepted || input.AggregateVersion != clientEventVersion+1 {
		return false, ErrSigningConflict
	}
	var offerID uuid.UUID
	var acceptedAt, now time.Time
	err = q.QueryRow(
		ctx,
		selectAcceptedOfferQuery,
		input.ApplicationID,
	).Scan(&offerID, &acceptedAt, &now)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrSigningConflict
	}
	if err != nil {
		return false, fmt.Errorf("lock accepted offer: %w", err)
	}
	if offerID != input.OfferID || input.SignedAt.Before(acceptedAt) ||
		input.SignedAt.After(now.Add(maxFutureSignatureSkew)) {
		return false, ErrSigningConflict
	}
	result, err := q.Exec(
		ctx,
		signAcceptedOfferQuery,
		input.OfferID,
		input.ApplicationID,
		input.SignedAt,
	)
	if err != nil {
		return false, fmt.Errorf("sign accepted offer: %w", err)
	}
	if result.RowsAffected() != 1 {
		return false, ErrSigningConflict
	}
	var newVersion int64
	err = q.QueryRow(
		ctx,
		updateCaseForSigningQuery,
		input.ApplicationID,
		caseVersion,
		input.AggregateVersion,
		now,
		now.Add(demoDisbursementDelay),
	).Scan(&newVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrSigningConflict
	}
	if err != nil {
		return false, fmt.Errorf("move case to signing: %w", err)
	}
	if _, err := q.Exec(ctx, insertSigningAuditQuery, uuid.New(), input.ApplicationID,
		newVersion, clientUserID, input.EventID, input.OfferID, input.SignedAt, now); err != nil {
		return false, fmt.Errorf("audit contract signing: %w", err)
	}
	correlation := input.CorrelationID
	if correlation == "" {
		correlation = input.EventID.String()
	}
	if _, err := servicing.OpenSigned(ctx, loanrepository.New(q), input.ApplicationID, now, correlation); err != nil {
		var rule *domain.Error
		if errors.As(err, &rule) && rule.Status == 422 {
			if err = assessmentrepository.RequireScheduleReview(ctx, q, input.ApplicationID, input.OfferID, newVersion, now); err != nil {
				return false, err
			}
			return true, nil
		}
		return false, fmt.Errorf("open signed loan: %w", err)
	}
	eventID := uuid.New()
	payload, err := publicstate.Signing(eventID, input.ApplicationID, newVersion, now)
	if err != nil {
		return false, fmt.Errorf("encode signing state: %w", err)
	}
	if _, err := publicstate.Publish(ctx, q, eventID,
		input.ApplicationID.String(), newVersion, payload); err != nil {
		return false, fmt.Errorf("write signing outbox: %w", err)
	}
	return true, nil
}
