package bankevents

import (
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	openapi "github.com/oapi-codegen/runtime/types"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
)

func catalogCredit(product *commonpb.Product) ([]common.FinancingMode, []common.SecurityKind, error) {
	var modes []common.FinancingMode
	for _, mode := range product.GetFinancingModes() {
		value := financingMode(mode)
		if !value.Valid() {
			return nil, nil, errors.New("invalid catalog financing mode")
		}
		modes = append(modes, value)
	}
	var kinds []common.SecurityKind
	for _, kind := range product.GetSecurityKinds() {
		value := securityKind(kind)
		if !value.Valid() {
			return nil, nil, errors.New("invalid catalog security kind")
		}
		kinds = append(kinds, value)
	}
	return modes, kinds, nil
}

func creditTerms(value *commonpb.CreditTerms) (*common.CreditTerms, error) {
	if value == nil {
		return nil, nil
	}
	mode := financingMode(value.GetFinancingMode())
	if !mode.Valid() || value.GetRepaymentMethod() != commonpb.RepaymentMethod_REPAYMENT_METHOD_DIFFERENTIATED ||
		value.GetInterestDayCount() != commonpb.InterestDayCount_INTEREST_DAY_COUNT_ACT_365_FIXED {
		return nil, errors.New("invalid bank offer credit terms")
	}
	terms := &common.CreditTerms{
		FinancingMode: mode, RepaymentMethod: common.DIFFERENTIATED, InterestDayCount: common.ACT365FIXED,
		SecurityRequirements: make([]common.SecurityRequirement, 0, len(value.GetSecurityRequirements())),
	}
	if value.ScheduleDate != nil {
		anchor, err := time.Parse(time.DateOnly, value.GetScheduleDate())
		if err != nil || mode != common.SINGLE {
			return nil, errors.New("invalid schedule date")
		}
		terms.ScheduleDate = &openapi.Date{Time: anchor}
		terms.PaymentLimitKopecks = value.PaymentLimitKopecks
		rows := make([]common.CreditPayment, 0, len(value.GetPaymentSchedule()))
		for _, p := range value.GetPaymentSchedule() {
			due, err := time.Parse(time.DateOnly, p.GetDueDate())
			if err != nil {
				return nil, err
			}
			rows = append(rows, common.CreditPayment{Number: int(p.GetNumber()), Period: p.GetPeriod(), DueDate: openapi.Date{Time: due}, PaymentKopecks: p.GetPaymentKopecks(), PrincipalKopecks: p.GetPrincipalKopecks(), InterestKopecks: p.GetInterestKopecks(), BalanceKopecks: p.GetBalanceKopecks()})
		}
		terms.PaymentSchedule = &rows
	}
	if mode == common.NONREVOLVINGLINE {
		deadline, err := time.Parse(time.DateOnly, value.GetDrawdownDeadline())
		if err != nil {
			return nil, errors.New("invalid bank offer drawdown deadline")
		}
		terms.DrawdownDeadline = &openapi.Date{Time: deadline}
	} else if value.DrawdownDeadline != nil {
		return nil, errors.New("unexpected drawdown deadline for single disbursement")
	}
	for _, item := range value.GetSecurityRequirements() {
		kind := securityKind(item.GetKind())
		if !kind.Valid() || strings.TrimSpace(item.GetDescription()) == "" {
			return nil, errors.New("invalid bank offer security requirement")
		}
		amount, err := coverageAmount(item.GetCoverageAmount())
		if err != nil {
			return nil, err
		}
		terms.SecurityRequirements = append(terms.SecurityRequirements, common.SecurityRequirement{
			Kind: kind, Description: item.GetDescription(), CoverageAmount: amount,
		})
	}
	return terms, nil
}

func publicSecurities(values []*commonpb.SecurityItem) ([]common.SecurityItem, error) {
	if len(values) == 0 {
		return nil, nil
	}
	result := make([]common.SecurityItem, 0, len(values))
	seen := make(map[uuid.UUID]bool, len(values))
	for _, value := range values {
		id, err := uuid.Parse(value.GetId())
		kind := securityKind(value.GetKind())
		status := common.SecurityItemStatus(strings.TrimPrefix(value.GetStatus().String(), "SECURITY_STATUS_"))
		if err != nil || id == uuid.Nil || seen[id] || !kind.Valid() || !status.Valid() {
			return nil, errors.New("invalid bank security item")
		}
		seen[id] = true
		amount, err := coverageAmount(value.GetCoverageAmount())
		if err != nil {
			return nil, err
		}
		documents := make([]uuid.UUID, 0, len(value.GetDocumentIds()))
		for _, raw := range value.GetDocumentIds() {
			documentID, err := uuid.Parse(raw)
			if err != nil || documentID == uuid.Nil {
				return nil, errors.New("invalid bank security document id")
			}
			documents = append(documents, documentID)
		}
		result = append(result, common.SecurityItem{
			Id: id, Kind: kind, Status: status, CoverageAmount: amount, DocumentIds: documents,
			ProviderName: value.GetProviderName(), ProviderInn: value.ProviderInn, Description: value.GetDescription(),
			PublicReason: value.PublicReason,
		})
	}
	return result, nil
}

func financingMode(value commonpb.FinancingMode) common.FinancingMode {
	return common.FinancingMode(strings.TrimPrefix(value.String(), "FINANCING_MODE_"))
}

func securityKind(value commonpb.SecurityKind) common.SecurityKind {
	return common.SecurityKind(strings.TrimPrefix(value.String(), "SECURITY_KIND_"))
}

func coverageAmount(value *commonpb.Money) (*common.Money, error) {
	if value == nil {
		return nil, nil
	}
	if err := validateMoney(value); err != nil || value.GetAmountKopecks() > 9007199254740991 {
		return nil, errors.New("invalid security coverage amount")
	}
	return &common.Money{AmountKopecks: value.GetAmountKopecks(), Currency: common.MoneyCurrencyRUB}, nil
}
