package gethandler

import (
	"strings"
	"time"

	"github.com/google/uuid"
	openapitypes "github.com/oapi-codegen/runtime/types"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
)

func toCreditTerms(t *domain.Terms) *common.CreditTerms {
	if t == nil {
		return nil
	}
	out := &common.CreditTerms{FinancingMode: common.FinancingMode(t.Mode), RepaymentMethod: common.CreditTermsRepaymentMethod(t.Method), InterestDayCount: common.CreditTermsInterestDayCount(t.DayCount), SecurityRequirements: []common.SecurityRequirement{}}
	if t.Deadline != nil {
		d, e := time.Parse(domain.DateLayout, *t.Deadline)
		if e == nil {
			out.DrawdownDeadline = &openapitypes.Date{Time: d}
		}
	}
	for _, r := range t.SecurityRequirements {
		v := common.SecurityRequirement{Kind: common.SecurityKind(r.Kind), Description: r.Description}
		if r.Coverage != nil {
			v.CoverageAmount = moneyPointer(rub(r.Coverage.Amount))
		}
		out.SecurityRequirements = append(out.SecurityRequirements, v)
	}
	if t.ScheduleDate != "" {
		if d, err := time.Parse(domain.DateLayout, t.ScheduleDate); err == nil {
			out.ScheduleDate = &openapitypes.Date{Time: d}
		}
	}
	out.PaymentLimitKopecks = t.PaymentLimit
	if t.PaymentSchedule != nil {
		payments := make([]common.CreditPayment, 0, len(t.PaymentSchedule))
		for _, p := range t.PaymentSchedule {
			due, _ := time.Parse(domain.DateLayout, p.DueDate)
			payments = append(payments, common.CreditPayment{Number: p.Number, Period: p.Period, DueDate: openapitypes.Date{Time: due}, PaymentKopecks: p.PaymentKopecks, PrincipalKopecks: p.PrincipalKopecks, InterestKopecks: p.InterestKopecks, BalanceKopecks: p.BalanceKopecks})
		}
		out.PaymentSchedule = &payments
	}
	return out
}

func toSecurity(s domain.Security) common.SecurityItem {
	out := common.SecurityItem{Id: s.ID, Kind: common.SecurityKind(s.Kind), ProviderName: s.ProviderName, ProviderInn: s.ProviderINN, Description: s.Description, DocumentIds: s.DocumentIDs, Status: common.SecurityItemStatus(s.Status), PublicReason: s.PublicReason}
	if s.Coverage != nil {
		out.CoverageAmount = moneyPointer(rub(s.Coverage.Amount))
	}
	return out
}

func toCreditRequest(p *commonpb.CreditRequest) *common.CreditRequest {
	if p == nil {
		return nil
	}
	out := &common.CreditRequest{FinancingMode: common.FinancingMode(strings.TrimPrefix(p.FinancingMode.String(), "FINANCING_MODE_")), Securities: []common.SecuritySubmission{}}
	for _, s := range p.Securities {
		v := common.SecuritySubmission{Kind: common.SecurityKind(strings.TrimPrefix(s.Kind.String(), "SECURITY_KIND_")), ProviderName: s.ProviderName, ProviderInn: s.ProviderInn, Description: s.Description, DocumentIds: []uuid.UUID{}}
		for _, raw := range s.DocumentIds {
			if id, e := uuid.Parse(raw); e == nil {
				v.DocumentIds = append(v.DocumentIds, id)
			}
		}
		if s.CoverageAmount != nil {
			v.CoverageAmount = moneyPointer(rub(s.CoverageAmount.AmountKopecks))
		}
		out.Securities = append(out.Securities, v)
	}
	return out
}
