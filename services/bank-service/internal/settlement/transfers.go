package settlement

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerevents"
	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
)

const (
	transferPaid    = "PAID"
	transferUnknown = "UNKNOWN"
	transferFailed  = "FAILED"
)

type Service struct{}

func New() *Service { return &Service{} }
func (s *Service) Apply(ctx context.Context, tx pgx.Tx, e *partnerpb.PartnerEvent) error {
	switch p := e.Payload.(type) {
	case *partnerpb.PartnerEvent_PayoutRequested:
		return s.request(ctx, tx, e, p.PayoutRequested)
	case *partnerpb.PartnerEvent_PayoutLookupRequested:
		return s.lookup(ctx, tx, e, p.PayoutLookupRequested)
	default:
		return errors.New("unsupported bank settlement event")
	}
}

func lock(ctx context.Context, tx pgx.Tx, id string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,43))`, id)
	return err
}

func validatePayoutRequest(e *partnerpb.PartnerEvent, p *partnerpb.PartnerPayoutRequested) error {
	if p == nil || p.PayoutId == "" || p.AttemptId == "" || p.StatementId == "" || p.PartnerId == "" || e.AggregateId != p.PayoutId || p.Amount.GetCurrency() != "RUB" || p.Amount.GetAmountKopecks() <= 0 {
		return errors.New("invalid payout request")
	}
	return nil
}

func (s *Service) request(ctx context.Context, tx pgx.Tx, e *partnerpb.PartnerEvent, p *partnerpb.PartnerPayoutRequested) error {
	if err := validatePayoutRequest(e, p); err != nil {
		return err
	}
	if err := lock(ctx, tx, p.PayoutId); err != nil {
		return err
	}
	var partner, statement, status string
	var amount int64
	err := tx.QueryRow(ctx, `SELECT partner_id,statement_id,amount_kopecks,status FROM bank_partner_transfers WHERE payout_id=$1 FOR UPDATE`, p.PayoutId).Scan(&partner, &statement, &amount, &status)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil && (partner != p.PartnerId || statement != p.StatementId || amount != p.Amount.AmountKopecks) {
		return emit(ctx, tx, e, p.PayoutId, p.AttemptId, transferFailed, "Идентификатор выплаты уже связан с другим переводом")
	}
	if err == nil && status == transferPaid {
		return emit(ctx, tx, e, p.PayoutId, p.AttemptId, transferPaid, "")
	}
	var reason string
	var attemptStatus string
	attemptErr := tx.QueryRow(ctx, `SELECT status,reason FROM bank_partner_transfer_attempts WHERE payout_id=$1 AND attempt_id=$2`, p.PayoutId, p.AttemptId).Scan(&attemptStatus, &reason)
	if attemptErr == nil {
		return emit(ctx, tx, e, p.PayoutId, p.AttemptId, attemptStatus, reason)
	}
	if !errors.Is(attemptErr, pgx.ErrNoRows) {
		return attemptErr
	}
	// UNKNOWN cannot be retried under a new attempt: reconcile the existing transfer.
	if status == transferUnknown {
		return emit(ctx, tx, e, p.PayoutId, p.AttemptId, transferUnknown, "Исход существующего перевода требует сверки")
	}
	var account, bic, name, mode string
	var active bool
	err = tx.QueryRow(ctx, `SELECT account_number,bic,recipient_name,active,mock_mode FROM bank_partner_accounts WHERE partner_id=$1 FOR UPDATE`, p.PartnerId).Scan(&account, &bic, &name, &active, &mode)
	status, reason = transferFailed, "Тестовые реквизиты получателя не зарегистрированы или недоступны"
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil && active {
		switch mode {
		case "CONFIRM":
			status, reason = transferPaid, ""
		case transferUnknown:
			status, reason = transferUnknown, "Банк пока не подтвердил исход перевода"
		case "FAIL":
			reason = "Мок-банк отклонил перевод до зачисления"
		}
	}
	if _, err = tx.Exec(ctx, `INSERT INTO bank_partner_transfers(payout_id,statement_id,partner_id,amount_kopecks,status) VALUES($1,$2,$3,$4,$5) ON CONFLICT(payout_id) DO UPDATE SET status=EXCLUDED.status`, p.PayoutId, p.StatementId, p.PartnerId, p.Amount.AmountKopecks, status); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO bank_partner_transfer_attempts(payout_id,attempt_id,status,reason) VALUES($1,$2,$3,$4)`, p.PayoutId, p.AttemptId, status, reason); err != nil {
		return err
	}
	if status == transferPaid {
		tag, err := tx.Exec(ctx, `INSERT INTO bank_money_transfers(id,payout_id,partner_id,account_number,bic,recipient_name,amount_kopecks) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(payout_id) DO NOTHING`, uuid.New(), p.PayoutId, p.PartnerId, account, bic, name, p.Amount.AmountKopecks)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errors.New("transfer already settled")
		}
		if _, err = tx.Exec(ctx, `UPDATE bank_partner_accounts SET balance_kopecks=balance_kopecks+$2 WHERE partner_id=$1`, p.PartnerId, p.Amount.AmountKopecks); err != nil {
			return err
		}
	}
	return emit(ctx, tx, e, p.PayoutId, p.AttemptId, status, reason)
}

func (s *Service) lookup(ctx context.Context, tx pgx.Tx, e *partnerpb.PartnerEvent, p *partnerpb.PartnerPayoutLookupRequested) error {
	if p == nil || p.PayoutId == "" || p.AttemptId == "" || e.AggregateId != p.PayoutId {
		return errors.New("invalid payout lookup")
	}
	if err := lock(ctx, tx, p.PayoutId); err != nil {
		return err
	}
	var status, reason string
	err := tx.QueryRow(ctx, `SELECT status FROM bank_partner_transfers WHERE payout_id=$1`, p.PayoutId).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return emit(ctx, tx, e, p.PayoutId, p.AttemptId, transferUnknown, "Перевод пока не найден в банке")
	}
	if err != nil {
		return err
	}
	if status == transferPaid {
		return emit(ctx, tx, e, p.PayoutId, p.AttemptId, status, "")
	}
	err = tx.QueryRow(ctx, `SELECT status,reason FROM bank_partner_transfer_attempts WHERE payout_id=$1 AND attempt_id=$2`, p.PayoutId, p.AttemptId).Scan(&status, &reason)
	if errors.Is(err, pgx.ErrNoRows) {
		status, reason = transferUnknown, "Попытка не найдена в банке"
	} else if err != nil {
		return err
	}
	return emit(ctx, tx, e, p.PayoutId, p.AttemptId, status, reason)
}

func emit(ctx context.Context, tx pgx.Tx, input *partnerpb.PartnerEvent, payout, attempt, status, reason string) error {
	result := &partnerpb.PartnerPayoutResult{PayoutId: payout, AttemptId: attempt}
	switch status {
	case transferPaid:
		var id string
		var confirmed time.Time
		if err := tx.QueryRow(ctx, `SELECT id::text,confirmed_at FROM bank_money_transfers WHERE payout_id=$1`, payout).Scan(&id, &confirmed); err != nil {
			return err
		}
		result.Result = &partnerpb.PartnerPayoutResult_Paid{Paid: &partnerpb.ConfirmedTransfer{MockTransferId: id, ConfirmedAt: timestamppb.New(confirmed)}}
	case transferFailed:
		result.Result = &partnerpb.PartnerPayoutResult_FailureReason{FailureReason: reason}
	default:
		result.Result = &partnerpb.PartnerPayoutResult_UnknownReason{UnknownReason: reason}
	}
	var version int64
	if err := tx.QueryRow(ctx, `SELECT count(*)+1 FROM partner_event_outbox WHERE aggregate_id=$1 AND topic='partner.settlements.bank'`, payout).Scan(&version); err != nil {
		return err
	}
	event := &partnerpb.PartnerEvent{EventId: uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprint("bank:result:", input.EventId))).String(), AggregateId: payout, AggregateVersion: version, OccurredAt: timestamppb.Now(), CorrelationId: input.CorrelationId, Payload: &partnerpb.PartnerEvent_PayoutResult{PayoutResult: result}}
	return partnerevents.Enqueue(ctx, tx, "partner.settlements.bank", event)
}
