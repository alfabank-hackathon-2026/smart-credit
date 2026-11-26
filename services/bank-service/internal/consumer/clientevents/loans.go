package clientevents

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
	servicing "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/loan"
)

type LoanReceiver interface {
	Receive(context.Context, servicing.Command) (bool, error)
}
type Router struct {
	Applications Receiver
	Loans        LoanReceiver
}

func (r *Router) Execute(ctx context.Context, e *eventspb.Event) (bool, error) {
	if e == nil {
		return false, errors.New("missing event")
	}
	if e.GetTrancheRequested() == nil && e.GetRepaymentRequested() == nil {
		return r.Applications.Execute(ctx, e)
	}
	if err := validateLoanEnvelope(e); err != nil {
		return false, err
	}

	id, err := uuid.Parse(e.EventId)
	if err != nil || id == uuid.Nil {
		return false, errors.New("invalid event_id")
	}
	loanID, err := uuid.Parse(e.AggregateId)
	if err != nil || loanID == uuid.Nil {
		return false, errors.New("invalid aggregate_id")
	}
	var org, request, loan string
	var amount *commonpb.Money
	var expected int64
	kind := "TRANCHE"
	if p := e.GetTrancheRequested(); p != nil {
		org, request, loan, amount, expected = p.OrgId, p.RequestId, p.LoanId, p.Amount, p.ExpectedLoanVersion
	} else {
		p := e.GetRepaymentRequested()
		org, request, loan, amount, expected = p.OrgId, p.RequestId, p.LoanId, p.Amount, p.ExpectedLoanVersion
		switch p.Kind {
		case commonpb.RepaymentKind_REPAYMENT_KIND_SCHEDULED:
			kind = "SCHEDULED"
		case commonpb.RepaymentKind_REPAYMENT_KIND_EARLY_PARTIAL:
			kind = "EARLY_PARTIAL"
		case commonpb.RepaymentKind_REPAYMENT_KIND_EARLY_FULL:
			kind = "EARLY_FULL"
		default:
			return false, errors.New("invalid repayment kind")
		}
	}
	orgID, err := uuid.Parse(org)
	if err != nil || orgID == uuid.Nil {
		return false, errors.New("invalid org_id")
	}
	requestID, err := uuid.Parse(request)
	if err != nil || requestID == uuid.Nil {
		return false, errors.New("invalid request_id")
	}
	if loan != loanID.String() || amount == nil || amount.Currency != "RUB" || amount.AmountKopecks <= 0 || amount.AmountKopecks > domain.MaxMoney || expected < 1 || expected > domain.MaxMoney {
		return false, errors.New("invalid loan command identity, version or amount")
	}
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(e)
	if err != nil {
		return false, err
	}
	if len(b) > 1048576 {
		return false, errors.New("event exceeds 1 MiB")
	}
	hash := sha256.Sum256(b)
	return r.Loans.Receive(ctx, servicing.Command{EventID: id, LoanID: loanID, OrgID: orgID, RequestID: requestID, CommandVersion: e.AggregateVersion, Expected: expected, Amount: amount.AmountKopecks, Kind: kind, Correlation: e.CorrelationId, Fingerprint: hash[:]})
}

func validateLoanEnvelope(e *eventspb.Event) error {
	if e.AggregateType != "Loan" || e.AggregateVersion < 1 || e.AggregateVersion > domain.MaxMoney || e.OccurredAt == nil || e.OccurredAt.CheckValid() != nil || strings.TrimSpace(e.CorrelationId) == "" {
		return errors.New("invalid loan event envelope")
	}
	return nil
}
