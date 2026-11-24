package loan

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	loanusecase "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/loan"
)

const loanAggregate = "Loan"

func (r *Repository) SaveCommand(ctx context.Context, command loanusecase.Command) (loanusecase.Accepted, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return loanusecase.Accepted{}, fmt.Errorf("begin loan command: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var current common.Loan
	var version, commandVersion int64
	err = tx.QueryRow(ctx, `
		SELECT loan, bank_version, command_version
		FROM client_loans WHERE org_id = $1 AND id = $2 FOR UPDATE`, command.OrgID, command.LoanID).
		Scan(&current, &version, &commandVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return loanusecase.Accepted{}, loanusecase.ErrNotFound
	}
	if err != nil {
		return loanusecase.Accepted{}, fmt.Errorf("lock loan for command: %w", err)
	}

	hash := commandHash(command)
	replay, found, err := readCommandReplay(ctx, tx, command, hash)
	if err != nil || found {
		return replay, err
	}
	if command.ExpectedVersion != version {
		return loanusecase.Accepted{}, loanusecase.ErrVersionConflict
	}
	now := time.Now().UTC()
	if err := loanusecase.ValidateCommand(command, current, now); err != nil {
		return loanusecase.Accepted{}, err
	}

	sequence := commandVersion + 1
	accepted, err := insertCommand(ctx, tx, command, hash, version, sequence, now)
	if err != nil {
		return loanusecase.Accepted{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return loanusecase.Accepted{}, fmt.Errorf("commit loan command: %w", err)
	}
	return accepted, nil
}

func commandHash(command loanusecase.Command) [32]byte {
	body, _ := json.Marshal(struct {
		Amount common.Money
		Kind   common.RepaymentKind
	}{Amount: command.Amount, Kind: command.RepaymentKind})
	return sha256.Sum256(body)
}

func readCommandReplay(ctx context.Context, tx pgx.Tx, command loanusecase.Command, hash [32]byte) (loanusecase.Accepted, bool, error) {
	var replay loanusecase.Accepted
	var storedHash []byte
	err := tx.QueryRow(ctx, `
		SELECT request_hash, response_body, response_version
		FROM client_loan_commands WHERE org_id = $1 AND loan_id = $2 AND kind = $3 AND idempotency_key = $4`,
		command.OrgID, command.LoanID, command.Operation, command.IdempotencyKey).
		Scan(&storedHash, &replay.Body, &replay.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return loanusecase.Accepted{}, false, nil
	}
	if err != nil {
		return loanusecase.Accepted{}, false, fmt.Errorf("read loan command replay: %w", err)
	}
	if !bytes.Equal(storedHash, hash[:]) {
		return loanusecase.Accepted{}, false, domain.ErrIdempotencyConflict
	}
	return replay, true, nil
}

func insertCommand(ctx context.Context, tx pgx.Tx, command loanusecase.Command, hash [32]byte, version, sequence int64, now time.Time) (loanusecase.Accepted, error) {
	requestID := uuid.New()
	accepted, event, eventType := buildCommand(command, requestID, version, sequence, now)
	body, err := json.Marshal(accepted)
	if err != nil {
		return loanusecase.Accepted{}, fmt.Errorf("encode pending loan request: %w", err)
	}
	payload, err := proto.Marshal(event)
	if err != nil {
		return loanusecase.Accepted{}, fmt.Errorf("encode loan event: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO client_loan_pending_requests (loan_id, request_id, kind, payload) VALUES ($1, $2, $3, $4)`,
		command.LoanID, requestID, command.Operation, body); err != nil {
		return loanusecase.Accepted{}, fmt.Errorf("save pending loan request: %w", err)
	}
	traceparent, tracestate := telemetry.TraceHeaders(ctx)
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox (event_id, aggregate_type, aggregate_id, aggregate_version, event_type, payload, traceparent, tracestate)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		event.EventId, loanAggregate, command.LoanID, sequence, eventType, payload, traceparent, tracestate); err != nil {
		return loanusecase.Accepted{}, fmt.Errorf("queue loan event: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO client_loan_commands (org_id, loan_id, kind, idempotency_key, request_hash, response_body, response_version)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		command.OrgID, command.LoanID, command.Operation, command.IdempotencyKey, hash[:], body, version); err != nil {
		return loanusecase.Accepted{}, fmt.Errorf("save idempotent loan result: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE client_loans SET command_version = $2 WHERE id = $1`, command.LoanID, sequence); err != nil {
		return loanusecase.Accepted{}, fmt.Errorf("advance loan command version: %w", err)
	}
	return loanusecase.Accepted{Body: body, Version: version}, nil
}

func buildCommand(command loanusecase.Command, requestID uuid.UUID, version, sequence int64, now time.Time) (any, *eventspb.Event, string) {
	correlationID := command.CorrelationID
	if correlationID == "" {
		correlationID = command.IdempotencyKey.String()
	}
	event := &eventspb.Event{
		EventId: uuid.NewString(), AggregateType: loanAggregate, AggregateId: command.LoanID.String(),
		AggregateVersion: sequence, OccurredAt: timestamppb.New(now), CorrelationId: correlationID,
	}
	amount := &commonpb.Money{Currency: string(command.Amount.Currency), AmountKopecks: command.Amount.AmountKopecks}
	if command.Operation == loanusecase.TrancheCommand {
		event.Payload = &eventspb.Event_TrancheRequested{TrancheRequested: &eventspb.TrancheRequested{
			LoanId: event.AggregateId, OrgId: command.OrgID.String(), RequestId: requestID.String(),
			Amount: amount, ExpectedLoanVersion: version,
		}}
		return common.TrancheRequest{
			Id: requestID, LoanId: command.LoanID, Amount: command.Amount, Status: common.TrancheRequestStatusPENDING, RequestedAt: now,
		}, event, "TrancheRequested"
	}
	event.Payload = &eventspb.Event_RepaymentRequested{RepaymentRequested: &eventspb.RepaymentRequested{
		LoanId: event.AggregateId, OrgId: command.OrgID.String(), RequestId: requestID.String(),
		Amount: amount, ExpectedLoanVersion: version,
		Kind: commonpb.RepaymentKind(commonpb.RepaymentKind_value["REPAYMENT_KIND_"+string(command.RepaymentKind)]),
	}}
	return common.Repayment{
		Id: requestID, LoanId: command.LoanID, Amount: command.Amount, Status: common.RepaymentStatusPENDING, RequestedAt: now,
		Kind: command.RepaymentKind,
	}, event, "RepaymentRequested"
}
