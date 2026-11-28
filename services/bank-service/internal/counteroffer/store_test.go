package counteroffer

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
)

func TestHTTPReviewPreservesImmutableFinancialTermsAndSafeText(t *testing.T) {
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	deadline, date := "2027-01-29", "2026-11-29"
	limit := int64(9007199254740991)
	explanation := "COUNTEROFFER_STATUS_объяснение банка"
	comment := "COUNTEROFFER_ACTION_пожелание агента"
	description := "SECURITY_KIND_описание обеспечения"
	r := &pb.CounterofferRevision{
		NegotiationId: uuid.NewString(), ApplicationId: uuid.NewString(), CaseId: uuid.NewString(), PartnerId: uuid.NewString(),
		ProposalVersion: 17, Status: pb.CounterofferStatus_COUNTEROFFER_STATUS_PENDING_AGENT,
		CreatedAt: timestamppb.New(now), ExpiresAt: timestamppb.New(now.Add(time.Hour)), BankExplanation: explanation,
		OriginalTerms: &pb.CounterofferOriginalTerms{ProductId: uuid.NewString(), ProductName: "FINANCING_MODE_название", ProductVersion: 9, Amount: &commonpb.Money{AmountKopecks: limit, Currency: "RUB"}, TermMonths: 12, FinancingMode: commonpb.FinancingMode_FINANCING_MODE_SINGLE, SecurityKinds: []commonpb.SecurityKind{commonpb.SecurityKind_SECURITY_KIND_GUARANTEE, commonpb.SecurityKind_SECURITY_KIND_COLLATERAL}},
		ProposedTerms: &pb.CounterofferTerms{ProductId: uuid.NewString(), ProductVersion: 11, ProductName: "Банк", Amount: &commonpb.Money{AmountKopecks: 123456789, Currency: "RUB"}, TermMonths: 12, RateBps: 1725, CreditTerms: &commonpb.CreditTerms{
			FinancingMode: commonpb.FinancingMode_FINANCING_MODE_SINGLE, DrawdownDeadline: &deadline, RepaymentMethod: commonpb.RepaymentMethod_REPAYMENT_METHOD_DIFFERENTIATED, InterestDayCount: commonpb.InterestDayCount_INTEREST_DAY_COUNT_ACT_365_FIXED,
			ScheduleDate: &date, PaymentLimitKopecks: &limit,
			SecurityRequirements: []*commonpb.SecurityRequirement{{Kind: commonpb.SecurityKind_SECURITY_KIND_COLLATERAL, Description: description, CoverageAmount: &commonpb.Money{AmountKopecks: limit, Currency: "RUB"}}},
			PaymentSchedule:      []*commonpb.CreditPayment{{Number: 1, Period: "2026-12", DueDate: "2026-12-29", PaymentKopecks: limit, PrincipalKopecks: 10000000, InterestKopecks: 110099, BalanceKopecks: 0}},
		}},
	}
	v := &pb.CounterofferReview{Version: 9007199254740993, Current: r, Revisions: []*pb.CounterofferRevision{proto.Clone(r).(*pb.CounterofferRevision)}, Decisions: []*pb.CounterofferDecision{{DecisionId: uuid.NewString(), NegotiationId: r.NegotiationId, ProposalVersion: 17, AgentId: uuid.NewString(), Action: pb.CounterofferAction_COUNTEROFFER_ACTION_REQUEST_CHANGES, Comment: &comment, DecidedAt: timestamppb.New(now), Result: pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_APPLIED}}, Route: &pb.CounterofferRoute{Version: 6, Recipient: pb.CounterofferRoute_PENDING, CheckedAt: timestamppb.New(now)}}
	// Unknown protobuf extensions must not turn into accidentally forwarded private fields.
	private := protowire.AppendString(protowire.AppendTag(nil, 999, protowire.BytesType), "private-document-id-assessment-score")
	v.ProtoReflect().SetUnknown(private)
	before := proto.Clone(v)
	out, err := HTTPReview(v)
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(v, before) {
		t.Fatal("HTTP conversion mutated persisted review")
	}
	if out.Version != v.Version || out.Current.ProposalVersion != 17 || out.Current.ProposedTerms.Amount.AmountKopecks != 123456789 || out.Current.OriginalTerms.Amount.AmountKopecks != limit {
		t.Fatalf("financial/version precision lost: %+v", out)
	}
	assertHTTPReviewEnums(t, out)
	terms := out.Current.ProposedTerms.CreditTerms
	if out.Current.BankExplanation != explanation || *out.Decisions[0].Comment != comment || terms.SecurityRequirements[0].Description != description || out.Current.OriginalTerms.ProductName != r.OriginalTerms.ProductName {
		t.Fatal("free text rewritten")
	}
	assertHTTPReviewSchedule(t, terms, limit, date, deadline)
	if !out.Current.ExpiresAt.Equal(r.ExpiresAt.AsTime()) || !out.Current.CreatedAt.Equal(now) {
		t.Fatal("timestamps changed")
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"private-document-id", "assessment", "internal_comment", "document_ids"} {
		if strings.Contains(string(raw), private) {
			t.Fatalf("private data leaked: %s", private)
		}
	}
	if !strings.Contains(string(raw), `"amount_kopecks":9007199254740991`) {
		t.Fatal("HTTP amount is not exact numeric JSON")
	}
}

func TestHTTPReviewPreservesBlockedRoute(t *testing.T) {
	v := &pb.CounterofferReview{Route: &pb.CounterofferRoute{Version: 4, Recipient: pb.CounterofferRoute_BLOCKED, BlockReason: pb.CounterofferBlockReason_COUNTEROFFER_BLOCK_REASON_GRANT_REVOKED, CheckedAt: timestamppb.Now()}}
	out, err := HTTPReview(v)
	if err != nil {
		t.Fatal(err)
	}
	if out.Route.BlockReason == nil || *out.Route.BlockReason != "GRANT_REVOKED" || out.Route.Recipient != "BLOCKED" || out.Route.Version != 4 {
		t.Fatalf("blocked route lost: %+v", out.Route)
	}
}

func assertHTTPReviewEnums(t *testing.T, out partner.CounterofferReview) {
	t.Helper()
	if out.Current.Status != "PENDING_AGENT" || out.Decisions[0].Action != "REQUEST_CHANGES" || out.Decisions[0].Result != "APPLIED" || out.Route.Recipient != "PENDING" || out.Route.BlockReason != nil {
		t.Fatalf("enum normalization failed: %+v", out)
	}
	if out.Current.OriginalTerms.FinancingMode == nil || *out.Current.OriginalTerms.FinancingMode != "SINGLE" || out.Current.OriginalTerms.SecurityKinds == nil || (*out.Current.OriginalTerms.SecurityKinds)[0] != "GUARANTEE" || (*out.Current.OriginalTerms.SecurityKinds)[1] != "COLLATERAL" {
		t.Fatalf("original enums = %+v", out.Current.OriginalTerms)
	}
	terms := out.Current.ProposedTerms.CreditTerms
	if terms.FinancingMode != "SINGLE" || terms.RepaymentMethod != "DIFFERENTIATED" || terms.InterestDayCount != "ACT_365_FIXED" || terms.SecurityRequirements[0].Kind != "COLLATERAL" {
		t.Fatalf("terms enums = %+v", terms)
	}
}

func assertHTTPReviewSchedule(t *testing.T, terms common.CreditTerms, limit int64, date, deadline string) {
	t.Helper()
	if terms.ScheduleDate == nil || terms.ScheduleDate.String() != date || terms.DrawdownDeadline == nil || terms.DrawdownDeadline.String() != deadline || terms.PaymentLimitKopecks == nil || *terms.PaymentLimitKopecks != limit || terms.PaymentSchedule == nil || len(*terms.PaymentSchedule) != 1 {
		t.Fatalf("schedule lost: %+v", terms)
	}
	p := (*terms.PaymentSchedule)[0]
	if p.Number != 1 || p.Period != "2026-12" || p.DueDate.String() != "2026-12-29" || p.PaymentKopecks != limit || p.PrincipalKopecks != 10000000 || p.InterestKopecks != 110099 || p.BalanceKopecks != 0 {
		t.Fatalf("payment changed: %+v", p)
	}
}
