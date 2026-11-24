package loan

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
)

var (
	ErrInvalidCommand  = errors.New("invalid loan command")
	ErrInvalidAmount   = errors.New("invalid loan command amount")
	ErrRepaymentKind   = errors.New("invalid repayment kind")
	ErrVersionConflict = errors.New("loan version conflict")
	ErrStateConflict   = errors.New("loan state conflicts with command")
	ErrDrawdownExpired = errors.New("drawdown window expired")
	ErrAvailableLimit  = errors.New("amount exceeds available limit")
)

type CommandKind string

const (
	TrancheCommand   CommandKind = "TRANCHE"
	RepaymentCommand CommandKind = "REPAYMENT"
)

type Command struct {
	OrgID           uuid.UUID
	LoanID          uuid.UUID
	IdempotencyKey  uuid.UUID
	ExpectedVersion int64
	CorrelationID   string
	Operation       CommandKind
	Amount          common.Money
	RepaymentKind   common.RepaymentKind
}

type Accepted struct {
	Body    json.RawMessage
	Version int64
}

type CommandRepository interface {
	SaveCommand(context.Context, Command) (Accepted, error)
}

type Writer struct{ repo CommandRepository }

func NewWriter(repo CommandRepository) *Writer { return &Writer{repo: repo} }

func (w *Writer) Request(ctx context.Context, command Command) (Accepted, error) {
	if command.OrgID == uuid.Nil || command.LoanID == uuid.Nil || command.IdempotencyKey == uuid.Nil || command.ExpectedVersion <= 0 ||
		(command.Operation != TrancheCommand && command.Operation != RepaymentCommand) {
		return Accepted{}, ErrInvalidCommand
	}
	return w.repo.SaveCommand(ctx, command)
}

// ValidateCommand uses the current projection for request admission. The bank checks financial conditions when it processes the event.
func ValidateCommand(command Command, current common.Loan, now time.Time) error {
	if command.Amount.Currency != common.MoneyCurrencyRUB || command.Amount.AmountKopecks <= 0 || command.Amount.AmountKopecks > 9007199254740991 {
		return ErrInvalidAmount
	}
	if command.Operation == RepaymentCommand && !command.RepaymentKind.Valid() {
		return ErrRepaymentKind
	}
	if current.Status == common.LoanStatusCLOSED {
		return ErrStateConflict
	}
	if command.Operation == TrancheCommand {
		if current.Terms.FinancingMode != common.NONREVOLVINGLINE || current.Status == common.LoanStatusOVERDUE {
			return ErrStateConflict
		}
		deadline := current.Terms.DrawdownDeadline
		if deadline == nil || !now.UTC().Before(deadline.AddDate(0, 0, 1)) {
			return ErrDrawdownExpired
		}
		if command.Amount.AmountKopecks > current.AvailableLimit.AmountKopecks {
			return ErrAvailableLimit
		}
	}
	return nil
}
