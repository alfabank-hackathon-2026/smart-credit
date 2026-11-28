package gethandler

import (
	"testing"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/creditcalc"
	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/model"
)

func TestFinalCounterofferPreservesSourceAndCompleteSchedule(t *testing.T) {
	negotiation, decision, pv := uuid.New(), uuid.New(), int64(8)
	limit := int64(600000)
	terms := domain.SingleTerms()
	terms.ScheduleDate = "2026-11-29"
	terms.PaymentLimit = &limit
	terms.PaymentSchedule = []creditcalc.Payment{{Number: 1, Period: "2026-12", DueDate: "2026-12-29", PaymentKopecks: 510001, PrincipalKopecks: 500000, InterestKopecks: 10001, BalanceKopecks: 500000}}
	out := toOffer(model.Offer{ID: uuid.New(), Kind: "OFFER", SourceNegotiationID: &negotiation, SourceProposalVersion: &pv, SourceDecisionID: &decision, CreditTerms: &terms})
	if out.SourceCounteroffer == nil || out.SourceCounteroffer.NegotiationId != negotiation || out.SourceCounteroffer.ProposalVersion != pv || out.SourceCounteroffer.DecisionId != decision {
		t.Fatalf("source lost: %+v", out.SourceCounteroffer)
	}
	got := out.CreditTerms
	if got.ScheduleDate == nil || got.ScheduleDate.String() != terms.ScheduleDate || got.PaymentLimitKopecks == nil || *got.PaymentLimitKopecks != limit || got.PaymentSchedule == nil || len(*got.PaymentSchedule) != 1 {
		t.Fatalf("incomplete terms: %+v", got)
	}
	p := (*got.PaymentSchedule)[0]
	if p.Number != 1 || p.Period != "2026-12" || p.DueDate.String() != "2026-12-29" || p.PaymentKopecks != 510001 || p.PrincipalKopecks != 500000 || p.InterestKopecks != 10001 || p.BalanceKopecks != 500000 {
		t.Fatalf("payment changed: %+v", p)
	}
	legacy := toOffer(model.Offer{ID: uuid.New(), CreditTerms: ptrTerms(domain.SingleTerms())})
	if legacy.SourceCounteroffer != nil || legacy.CreditTerms.ScheduleDate != nil || legacy.CreditTerms.PaymentSchedule != nil {
		t.Fatalf("legacy provenance/schedule invented: %+v", legacy)
	}
}
func ptrTerms(v domain.Terms) *domain.Terms { return &v }
