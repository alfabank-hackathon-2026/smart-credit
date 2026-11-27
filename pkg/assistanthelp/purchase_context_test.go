package assistanthelp

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/creditcalc"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

func TestComparisonKeepsConfirmedNeedsAndDoesNotExposeCandidateIDs(t *testing.T) {
	now := time.Now().UTC()
	total, first, own := int64(500000000), int64(280000000), int64(0)
	s, err := creditcalc.BuildSchedule(creditcalc.Terms{AmountKopecks: 300000000, TermMonths: 12, RateBPS: 1800}, now)
	if err != nil {
		t.Fatal(err)
	}
	preferences := assessment.Preferences{PurchaseNeed: &assessment.PurchaseNeed{TotalKopecks: total, RequiredNowKopecks: &first, OwnFundsKopecks: &own, Mode: "STAGED", Confirmed: true}}
	v := View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "v1", Preferences: &preferences, Public: &assessment.PublicResult{ID: "calc", ValidUntil: now.Add(time.Hour), Candidates: []assessment.Candidate{{ID: "internal-candidate-a", ProductName: "Продукт", Schedule: s}, {ID: "internal-candidate-b", ProductName: "Продукт", Schedule: s}}}}
	c := Context(v, pb.Audience_AUDIENCE_ANALYST, now)
	request := &pb.HelpRequest{RequestId: "11111111-1111-4111-8111-111111111111", Context: c, Mode: pb.HelpMode_HELP_MODE_COMPARE_OPTIONS, Detail: pb.Detail_DETAIL_DETAILED, Locale: "ru-RU", TargetIds: []string{"internal-candidate-a", "internal-candidate-b"}}
	answer, err := Fallback(request, pb.FallbackReason_FALLBACK_REASON_MODEL_TIMEOUT, now)
	if err != nil {
		t.Fatal(err)
	}
	text := ""
	for _, b := range answer.Blocks {
		for _, item := range b.Items {
			text += item.Text
		}
	}
	if !strings.Contains(text, "Клиент подтвердил") || !strings.Contains(strings.ToLower(text), "закупка по этапам подтверждена") {
		t.Fatal("comparison lost the actual confirmed business need")
	}
	if strings.Contains(text, "internal-candidate") {
		t.Fatal("internal identifier exposed in prose")
	}
	preferences.PurchaseNeed.Mode = "ALL_NOW"
	preferences.PurchaseNeed.RequiredNowKopecks = &total
	changed := Context(v, pb.Audience_AUDIENCE_ANALYST, now)
	if c.ContextId == changed.ContextId {
		t.Fatal("changed need kept old context revision hash")
	}
}

func TestLineLimitIsNotCashAvailableForPurchase(t *testing.T) {
	now := time.Now().UTC()
	total, first, own := int64(500000000), int64(280000000), int64(0)
	for _, mode := range []string{"NON_REVOLVING_LINE", ""} {
		v := View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "v1", Preferences: &assessment.Preferences{PurchaseNeed: &assessment.PurchaseNeed{TotalKopecks: total, RequiredNowKopecks: &first, OwnFundsKopecks: &own, Mode: "STAGED", Confirmed: true}}, Offer: &pb.OfferContext{Id: "offer", ProductName: "Продукт", AmountKopecks: 300000000, TermMonths: 12, RateBps: 1800, FinancingMode: mode, ExpiresAt: timestamppb.New(now.Add(time.Hour))}}
		c := Context(v, pb.Audience_AUDIENCE_CLIENT, now)
		for _, statement := range c.Statements {
			for _, variant := range statement.Variants {
				if strings.Contains(variant.Text, "По актуальной оферте дефицит первого этапа") {
					t.Fatal("line limit or unknown mode was treated as an immediate cash disbursement")
				}
			}
		}
	}
}
