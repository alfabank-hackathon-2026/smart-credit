package bankevents

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	openapi "github.com/oapi-codegen/runtime/types"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

func applyLoanState(ctx context.Context, tx Tx, event *eventspb.Event) (bool, error) {
	snapshot, err := decodeLoanState(event)
	if err != nil {
		return false, err
	}
	loan := snapshot.Loan
	result, err := tx.Exec(ctx, `
		INSERT INTO client_loans (id, application_id, org_id, bank_version, status, opened_at, loan, history)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (id) DO UPDATE
		SET bank_version = EXCLUDED.bank_version, status = EXCLUDED.status,
		    opened_at = EXCLUDED.opened_at, loan = EXCLUDED.loan, history = EXCLUDED.history
		WHERE client_loans.bank_version < EXCLUDED.bank_version
		  AND client_loans.org_id = EXCLUDED.org_id AND client_loans.application_id = EXCLUDED.application_id`,
		loan.Id, loan.ApplicationId, loan.OrgId, loan.Version, loan.Status, loan.OpenedAt, loan, snapshot.History)
	if err != nil {
		return false, fmt.Errorf("save loan projection: %w", err)
	}
	if result.RowsAffected() == 0 {
		var sameOwner bool
		err := tx.QueryRow(ctx, `SELECT org_id = $2 AND application_id = $3 FROM client_loans WHERE id = $1`,
			loan.Id, loan.OrgId, loan.ApplicationId).Scan(&sameOwner)
		if err != nil {
			return false, fmt.Errorf("read current loan owner: %w", err)
		}
		if !sameOwner {
			return false, errors.New("bank loan owner or application changed")
		}
		return false, nil
	}
	if err := reconcileLoanRequests(ctx, tx, snapshot); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO client_loan_list_versions (org_id, version) VALUES ($1, 1)
		ON CONFLICT (org_id) DO UPDATE SET version = client_loan_list_versions.version + 1`, loan.OrgId); err != nil {
		return false, fmt.Errorf("advance loan list version: %w", err)
	}
	return true, nil
}

func reconcileLoanRequests(ctx context.Context, tx Tx, snapshot model.LoanSnapshot) error {
	var trancheIDs, repaymentIDs []uuid.UUID
	for _, request := range snapshot.History.Tranches {
		if request.Status != common.TrancheRequestStatusPENDING {
			trancheIDs = append(trancheIDs, request.Id)
		}
	}
	for _, request := range snapshot.History.Repayments {
		if request.Status != common.RepaymentStatusPENDING {
			repaymentIDs = append(repaymentIDs, request.Id)
		}
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM client_loan_pending_requests
		WHERE loan_id = $1 AND (
		    (kind = 'TRANCHE' AND request_id = ANY($2::uuid[])) OR
		    (kind = 'REPAYMENT' AND request_id = ANY($3::uuid[]))
		)`, snapshot.Loan.Id, trancheIDs, repaymentIDs); err != nil {
		return fmt.Errorf("reconcile loan requests: %w", err)
	}
	return nil
}

func decodeLoanState(event *eventspb.Event) (model.LoanSnapshot, error) {
	state := event.GetLoanPublicStatePublished()
	if len(state.GetTrancheRequests()) > 100 || len(state.GetRepayments()) > 100 {
		return model.LoanSnapshot{}, errors.New("bank loan snapshot exceeds operation limits")
	}
	value := state.GetLoan()
	var decoder loanDecoder
	loan := decoder.loan(value)
	decoder.check(loan.Id.String() == event.GetAggregateId() && loan.OrgId == decoder.id(state.GetOrgId()) &&
		loan.Version == event.GetAggregateVersion(), "loan envelope identity or version")

	history := model.LoanHistory{
		Schedule:     make([]common.ScheduleEntry, 0, len(state.GetSchedule())),
		Tranches:     make([]common.TrancheRequest, 0, len(state.GetTrancheRequests())),
		Repayments:   make([]common.Repayment, 0, len(state.GetRepayments())),
		Transactions: make([]common.LoanTransaction, 0, len(state.GetTransactions())),
	}
	for _, row := range state.GetSchedule() {
		history.Schedule = append(history.Schedule, decoder.schedule(row))
	}
	for _, row := range state.GetTrancheRequests() {
		item := decoder.tranche(row)
		decoder.check(item.LoanId == loan.Id, "tranche loan")
		history.Tranches = append(history.Tranches, item)
	}
	for _, row := range state.GetRepayments() {
		item := decoder.repayment(row)
		decoder.check(item.LoanId == loan.Id, "repayment loan")
		history.Repayments = append(history.Repayments, item)
	}
	for _, row := range state.GetTransactions() {
		item := decoder.transaction(row)
		decoder.check(item.LoanId == loan.Id, "transaction loan")
		history.Transactions = append(history.Transactions, item)
	}
	decoder.check(uniqueLoanIDs(history.Schedule, func(row common.ScheduleEntry) uuid.UUID { return row.Id }) &&
		uniqueLoanIDs(history.Tranches, func(row common.TrancheRequest) uuid.UUID { return row.Id }) &&
		uniqueLoanIDs(history.Repayments, func(row common.Repayment) uuid.UUID { return row.Id }) &&
		uniqueLoanIDs(history.Transactions, func(row common.LoanTransaction) uuid.UUID { return row.Id }), "duplicate history id")
	return model.LoanSnapshot{Loan: loan, History: history}, decoder.err
}

func uniqueLoanIDs[T any](rows []T, id func(T) uuid.UUID) bool {
	seen := make(map[uuid.UUID]bool, len(rows))
	for _, row := range rows {
		key := id(row)
		if seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

// Keep the first validation error while decoding the public snapshot.
type loanDecoder struct{ err error }

func (d *loanDecoder) check(valid bool, field string) {
	if !valid && d.err == nil {
		d.err = fmt.Errorf("invalid bank loan snapshot: %s", field)
	}
}

func (d *loanDecoder) id(raw string) uuid.UUID {
	id, err := uuid.Parse(raw)
	d.check(err == nil && id != uuid.Nil, "UUID")
	return id
}

func (d *loanDecoder) money(value *commonpb.Money) common.Money {
	d.check(validateMoney(value) == nil && value.GetAmountKopecks() <= 9007199254740991, "RUB amount")
	return common.Money{Currency: common.MoneyCurrencyRUB, AmountKopecks: value.GetAmountKopecks()}
}

func (d *loanDecoder) optionalMoney(value *commonpb.Money) *common.Money {
	if value == nil {
		return nil
	}
	result := d.money(value)
	return &result
}

func (d *loanDecoder) date(raw string) openapi.Date {
	date, err := time.Parse(time.DateOnly, raw)
	d.check(err == nil, "calendar date")
	return openapi.Date{Time: date}
}

func (d *loanDecoder) timestamp(value *timestamppb.Timestamp) time.Time {
	d.check(value != nil && value.CheckValid() == nil, "timestamp")
	return value.AsTime()
}

func (d *loanDecoder) optionalTimestamp(value *timestamppb.Timestamp) *time.Time {
	if value == nil {
		return nil
	}
	result := d.timestamp(value)
	return &result
}

func (d *loanDecoder) loan(value *commonpb.Loan) common.Loan {
	status := common.LoanStatus(strings.TrimPrefix(value.GetStatus().String(), "LOAN_STATUS_"))
	d.check(status.Valid() && value.GetRateBps() >= 0, "loan status or rate")
	terms, err := creditTerms(value.GetTerms())
	d.check(err == nil && terms != nil, "credit terms")
	securities, err := publicSecurities(value.GetSecurities())
	d.check(err == nil, "securities")
	if securities == nil {
		securities = []common.SecurityItem{}
	}
	loan := common.Loan{
		Id: d.id(value.GetId()), OrgId: d.id(value.GetOrgId()), ApplicationId: d.id(value.GetApplicationId()),
		Status: status, Version: value.GetVersion(), RateBps: int(value.GetRateBps()), BorrowerName: value.GetBorrowerName(),
		OpenedAt: d.timestamp(value.GetOpenedAt()), MaturityDate: d.date(value.GetMaturityDate()), AsOfDate: d.date(value.GetAsOfDate()),
		LimitAmount: d.money(value.GetLimitAmount()), AvailableLimit: d.money(value.GetAvailableLimit()),
		TotalDisbursed: d.money(value.GetTotalDisbursed()), PrincipalOutstanding: d.money(value.GetPrincipalOutstanding()),
		AccruedInterest: d.money(value.GetAccruedInterest()), OverduePrincipal: d.money(value.GetOverduePrincipal()),
		OverdueInterest: d.money(value.GetOverdueInterest()), Securities: securities,
	}
	if terms != nil {
		loan.Terms = *terms
	}
	if payment := value.GetNextPayment(); payment != nil {
		next := d.schedule(payment)
		loan.NextPayment = &next
	}
	return loan
}

func (d *loanDecoder) schedule(value *commonpb.ScheduleEntry) common.ScheduleEntry {
	status := common.ScheduleEntryStatus(strings.TrimPrefix(value.GetStatus().String(), "SCHEDULE_STATUS_"))
	d.check(status.Valid(), "schedule status")
	return common.ScheduleEntry{
		Id: d.id(value.GetId()), DueDate: d.date(value.GetDueDate()), Status: status,
		PrincipalDue: d.money(value.GetPrincipalDue()), InterestDue: d.money(value.GetInterestDue()),
		PrincipalPaid: d.money(value.GetPrincipalPaid()), InterestPaid: d.money(value.GetInterestPaid()),
	}
}

func (d *loanDecoder) tranche(value *commonpb.TrancheRequest) common.TrancheRequest {
	if value == nil {
		d.check(false, "missing tranche")
		return common.TrancheRequest{}
	}
	status := common.TrancheRequestStatus(strings.TrimPrefix(value.GetStatus().String(), "TRANCHE_STATUS_"))
	d.check(status.Valid(), "tranche status")
	return common.TrancheRequest{
		Id: d.id(value.GetId()), LoanId: d.id(value.GetLoanId()), Amount: d.money(value.GetAmount()), Status: status,
		RequestedAt: d.timestamp(value.GetRequestedAt()), ProcessedAt: d.optionalTimestamp(value.GetProcessedAt()),
		PublicReason: value.PublicReason,
	}
}

func (d *loanDecoder) repayment(value *commonpb.Repayment) common.Repayment {
	if value == nil {
		d.check(false, "missing repayment")
		return common.Repayment{}
	}
	status := common.RepaymentStatus(strings.TrimPrefix(value.GetStatus().String(), "REPAYMENT_STATUS_"))
	kind := common.RepaymentKind(strings.TrimPrefix(value.GetKind().String(), "REPAYMENT_KIND_"))
	d.check(status.Valid() && kind.Valid(), "repayment status or kind")
	return common.Repayment{
		Id: d.id(value.GetId()), LoanId: d.id(value.GetLoanId()), Amount: d.money(value.GetAmount()), Status: status, Kind: kind,
		RequestedAt: d.timestamp(value.GetRequestedAt()), ProcessedAt: d.optionalTimestamp(value.GetProcessedAt()),
		PrincipalApplied: d.optionalMoney(value.GetPrincipalApplied()), InterestApplied: d.optionalMoney(value.GetInterestApplied()),
		PublicReason: value.PublicReason,
	}
}

func (d *loanDecoder) transaction(value *commonpb.LoanTransaction) common.LoanTransaction {
	if value == nil {
		d.check(false, "missing transaction")
		return common.LoanTransaction{}
	}
	kind := common.LoanTransactionKind(strings.TrimPrefix(value.GetKind().String(), "LOAN_TRANSACTION_KIND_"))
	d.check(kind.Valid(), "transaction kind")
	item := common.LoanTransaction{
		Id: d.id(value.GetId()), LoanId: d.id(value.GetLoanId()), Kind: kind, Amount: d.money(value.GetAmount()),
		BusinessDate: d.date(value.GetBusinessDate()), PostedAt: d.timestamp(value.GetPostedAt()),
		PrincipalComponent: d.money(value.GetPrincipalComponent()), InterestComponent: d.money(value.GetInterestComponent()),
	}
	if value.RequestId != nil {
		id := d.id(*value.RequestId)
		item.RequestId = &id
	}
	return item
}
