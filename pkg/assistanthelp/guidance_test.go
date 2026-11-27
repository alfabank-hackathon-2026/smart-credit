package assistanthelp

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/creditcalc"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

func TestCoverageUsesConfirmedFirstStageAndTotal(t *testing.T) {
	for _, tc := range []struct {
		first, funds, firstGap, totalGap int64
		action                           string
	}{
		{280, 0, 0, 200, "FUND_FIRST_STAGE"},
		{350, 0, 50, 200, "DISCUSS_GAP"},
		{500, 0, 200, 200, "DISCUSS_GAP"},
		{500, 200, 0, 0, "COVERS_TOTAL"},
	} {
		got, err := calculateCoverage(300, CoverageInput{Total: 500, RequiredNow: tc.first, OwnFunds: tc.funds})
		if err != nil || got.FirstGap != tc.firstGap || got.TotalGap != tc.totalGap || got.Action != tc.action {
			t.Fatalf("first=%d funds=%d: got %+v, %v", tc.first, tc.funds, got, err)
		}
	}
	if _, err := calculateCoverage(300, CoverageInput{Total: 100, RequiredNow: 101}); err == nil {
		t.Fatal("accepted an inconsistent budget")
	}
}

func TestAnalystGuidanceUsesCurrentVerifiedCandidates(t *testing.T) {
	now := time.Now()
	minimum := int64(280)
	input := AnalystInput{
		Status: "MANUAL_REVIEW", Amount: 500, Term: 12, ProductID: "product",
		Preferences: assessment.Preferences{MinimumUsefulAmountKopecks: &minimum},
		Result: &assessment.Result{
			Status: "READY_FOR_CONFIRMATION", ValidUntil: now.Add(time.Minute),
			Checks: assessment.CheckResult{Conclusion: "CLEAR"},
			Candidates: []assessment.Candidate{
				{ID: "expired", ValidUntil: now, Schedule: creditcalc.Schedule{Terms: creditcalc.Terms{AmountKopecks: 500}}},
				{ID: "too-small", ValidUntil: now.Add(time.Minute), Schedule: creditcalc.Schedule{Terms: creditcalc.Terms{AmountKopecks: 250}}},
				{ID: "current", ProductID: "product", ValidUntil: now.Add(time.Minute), Schedule: creditcalc.Schedule{Terms: creditcalc.Terms{AmountKopecks: 300}}},
			},
		},
	}
	got, options := adviseAnalyst(input, now)
	if got.Action != "COUNTER" || got.CandidateID != "current" || len(options) != 1 {
		t.Fatalf("got %+v and %d options", got, len(options))
	}
	input.Preferences.MinimumUsefulAmountKopecks = nil
	got, _ = adviseAnalyst(input, now)
	if got.Action != "REVIEW" || got.CandidateID != "" {
		t.Fatalf("assumed consent to reduce the Amount: %+v", got)
	}
	input.Result.Status = "MANUAL_REVIEW"
	input.Result.Issues = []assessment.Issue{{Code: "DEBT_CONFLICT"}}
	got, _ = adviseAnalyst(input, now)
	if got.Action != "REVIEW" || got.CandidateID != "" {
		t.Fatalf("recommended conditions despite a data conflict: %+v", got)
	}
	input.Result.ValidUntil = now
	got, _ = adviseAnalyst(input, now)
	if got.Action != "RECHECK" || got.CandidateID != "" {
		t.Fatalf("used an expired assessment: %+v", got)
	}
}

func TestPurchaseGuidanceRequiresCurrentOfferAndConfirmedBudget(t *testing.T) {
	current := ClientOffer{ID: "offer", Version: 2, Amount: 300, ExpiresAt: time.Now().Add(time.Minute)}
	cases := []struct {
		body     string
		want     int
		contains string
	}{
		{`{"version":2,"offer_id":"offer","budget":{"total_kopecks":500,"required_now_kopecks":280,"own_funds_kopecks":0}}`, 200, "FUND_FIRST_STAGE"},
		{`{"version":1,"offer_id":"offer","budget":{"total_kopecks":500,"required_now_kopecks":280,"own_funds_kopecks":0}}`, 409, "CONTEXT_STALE"},
		{`{"version":2,"offer_id":"revoked","description":"Станок"}`, 409, "CONTEXT_STALE"},
		{`{"version":2,"offer_id":"offer","description":"Станок"}`, 200, `"suggestion":{}`},
		{`{"version":2,"offer_id":"offer","description":"Станок","budget":{"total_kopecks":500}}`, 400, "INVALID_GUIDANCE_REQUEST"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
		rec := httptest.NewRecorder()
		ServePurchase(rec, req, "", func(context.Context) (ClientOffer, error) { return current, nil })
		if rec.Code != tc.want || !strings.Contains(rec.Body.String(), tc.contains) {
			t.Fatalf("body %s: got %d, %s", tc.body, rec.Code, rec.Body.String())
		}
	}
}

func TestAnalystGuidanceRejectsAssessmentChangedDuringRequest(t *testing.T) {
	loads := 0
	load := func(context.Context) (AnalystSnapshot, error) {
		loads++
		return AnalystSnapshot{
			Version: 2, Generation: 1,
			Input: AnalystInput{Status: "MANUAL_REVIEW", Result: &assessment.Result{ID: strconv.Itoa(loads)}},
		}, nil
	}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"version":2}`))
	rec := httptest.NewRecorder()
	ServeRecommendation(rec, req, "", load)
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "CONTEXT_STALE") {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
}

func TestGuidanceHonorsPrimaryPriorityAndShowsExistingRequest(t *testing.T) {
	candidates := []assessment.Candidate{
		{ID: "higher", Schedule: creditcalc.Schedule{PaymentKopecks: 50, TotalPaymentKopecks: 100}},
		{ID: "lower", Schedule: creditcalc.Schedule{PaymentKopecks: 30, TotalPaymentKopecks: 120}},
		{ID: "tie", Schedule: creditcalc.Schedule{PaymentKopecks: 30, TotalPaymentKopecks: 140}},
	}
	best := optionsAtBestPriority(append([]assessment.Candidate(nil), candidates...), "LOW_PAYMENT")
	if len(best) != 2 || best[0].ID != "lower" || best[1].ID != "tie" {
		t.Fatalf("got the wrong candidates for a lower payment: %+v", best)
	}
	best = optionsAtBestPriority(append([]assessment.Candidate(nil), candidates...), "LOW_TOTAL_COST")
	if len(best) != 1 || best[0].ID != "higher" {
		t.Fatalf("got the wrong candidates for a lower total cost: %+v", best)
	}

	rec, options := adviseAnalyst(AnalystInput{Status: "NEEDS_INFO", OpenRequestID: "open", OpenRequestMessage: "Запрошен график долгов"}, time.Now())
	if rec.Action != "WAIT_INFO" || len(options) != 0 || !slices.Contains(rec.Reasons, "Запрошен график долгов") {
		t.Fatalf("expected a recommendation to wait for the existing request: %+v", rec)
	}
}

func TestRecommendationRejectsTermOverflowBeforeBuildingGuideOptions(t *testing.T) {
	for _, rawTerm := range []string{"2147483648", "-2147483649"} {
		t.Run(rawTerm, func(t *testing.T) {
			term, err := strconv.Atoi(rawTerm)
			if err != nil {
				t.Skip("test requires an int wider than int32")
			}

			expires := time.Now().Add(time.Hour)
			snapshot := AnalystSnapshot{
				Version: 1,
				Input: AnalystInput{
					Status: "MANUAL_REVIEW", Amount: 100, Term: 12, ProductID: "product",
					Result: &assessment.Result{
						Status: "READY_FOR_CONFIRMATION", ValidUntil: expires,
						Checks: assessment.CheckResult{Conclusion: "CLEAR"},
						Candidates: []assessment.Candidate{
							{
								ID: "first", ProductID: "product", ValidUntil: expires,
								Schedule: creditcalc.Schedule{Terms: creditcalc.Terms{AmountKopecks: 100, TermMonths: term}},
							},
							{
								ID: "second", ProductID: "product", ValidUntil: expires,
								Schedule: creditcalc.Schedule{Terms: creditcalc.Terms{AmountKopecks: 100, TermMonths: 12}},
							},
						},
					},
				},
			}
			loads := 0
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"version":1}`))
			rec := httptest.NewRecorder()
			ServeRecommendation(rec, req, "", func(context.Context) (AnalystSnapshot, error) {
				loads++
				return snapshot, nil
			})
			if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "CONTEXT_STALE") || loads != 1 {
				t.Fatalf("got status %d, body %s, loads %d", rec.Code, rec.Body.String(), loads)
			}
		})
	}
}

type guidanceReplyServer struct {
	pb.UnimplementedAssistantHelpServiceServer
	response *pb.GuideResponse
}

func (s *guidanceReplyServer) Guide(context.Context, *pb.GuideRequest) (*pb.GuideResponse, error) {
	return s.response, nil
}

func startGuidanceReplyServer(t *testing.T, response *pb.GuideResponse) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	pb.RegisterAssistantHelpServiceServer(server, &guidanceReplyServer{response: response})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	t.Cleanup(func() { _ = listener.Close() })
	return listener.Addr().String()
}

func TestPurchaseGuidancePreservesRulesAndFallbackAttribution(t *testing.T) {
	for _, tc := range []struct{ version, source string }{
		{"rules", "rules"},
		{"guidance-fallback:MODEL_TIMEOUT", "rules"},
		{"guidance-fallback:QUEUE_FULL", "rules"},
		{"", "rules"},
		{"qwen", "model"},
	} {
		t.Run(tc.version, func(t *testing.T) {
			total, first := int64(500_000_000), int64(280_000_000)
			target := startGuidanceReplyServer(t, &pb.GuideResponse{
				ModelVersion: tc.version,
				Result:       &pb.GuideResponse_Purchase{Purchase: &pb.PurchaseDraft{TotalKopecks: &total, RequiredNowKopecks: &first}},
			})
			request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"version":2,"offer_id":"offer","description":"Станок сейчас, линия позже"}`))
			recorder := httptest.NewRecorder()
			ServePurchase(recorder, request, target, func(context.Context) (ClientOffer, error) {
				return ClientOffer{ID: "offer", Version: 2, Amount: 300_000_000, ExpiresAt: time.Now().Truncate(time.Hour).Add(2 * time.Hour)}, nil
			})
			var result struct {
				Suggestion PurchaseSuggestion `json:"suggestion"`
				Source     string             `json:"source"`
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if recorder.Code != 200 || result.Source != tc.source || result.Suggestion.Total == nil || *result.Suggestion.Total != total || result.Suggestion.RequiredNow == nil || *result.Suggestion.RequiredNow != first {
				t.Fatalf("got %d %s, want preserved amounts and source %s", recorder.Code, recorder.Body.String(), tc.source)
			}
		})
	}
}

func TestAnalystGuidanceDoesNotLabelDeterministicRankingAsModel(t *testing.T) {
	for _, tc := range []struct{ version, source string }{
		{"rules", "rules"},
		{"guidance-fallback:MODEL_UNAVAILABLE", "rules"},
		{"", "rules"},
		{"qwen", "model"},
	} {
		t.Run(tc.version, func(t *testing.T) {
			target := startGuidanceReplyServer(t, &pb.GuideResponse{ModelVersion: tc.version, Result: &pb.GuideResponse_CandidateId{CandidateId: "second"}})
			expires := time.Now().Add(time.Hour)
			snapshot := AnalystSnapshot{Version: 1, Input: AnalystInput{
				Status: "MANUAL_REVIEW", Amount: 500_000_000, Term: 12, ProductID: "product",
				Result: &assessment.Result{
					ID: "assessment", Status: "READY_FOR_CONFIRMATION", ValidUntil: expires,
					Checks: assessment.CheckResult{Conclusion: "CLEAR"},
					Candidates: []assessment.Candidate{
						{ID: "first", ProductID: "product", ValidUntil: expires, Schedule: creditcalc.Schedule{Terms: creditcalc.Terms{AmountKopecks: 500_000_000, TermMonths: 12}}},
						{ID: "second", ProductID: "product", ValidUntil: expires, Schedule: creditcalc.Schedule{Terms: creditcalc.Terms{AmountKopecks: 500_000_000, TermMonths: 12}}},
					},
				},
			}}
			request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"version":1}`))
			recorder := httptest.NewRecorder()
			ServeRecommendation(recorder, request, target, func(context.Context) (AnalystSnapshot, error) { return snapshot, nil })
			var result Recommendation
			if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if recorder.Code != 200 || result.CandidateID != "second" || result.Source != tc.source {
				t.Fatalf("got %d %s, want second candidate with source %s", recorder.Code, recorder.Body.String(), tc.source)
			}
		})
	}
}

func TestConfirmedNeedChangesBothCoverageAndAnalystRecommendation(t *testing.T) {
	now := time.Now()
	minimum := int64(280_000_000)
	input := AnalystInput{
		Status: "MANUAL_REVIEW", Amount: 500_000_000, Term: 12, ProductID: "product",
		Preferences: assessment.Preferences{MinimumUsefulAmountKopecks: &minimum},
		Result: &assessment.Result{
			ID: "assessment", Status: "READY_FOR_CONFIRMATION", ValidUntil: now.Add(time.Hour), Checks: assessment.CheckResult{Conclusion: "CLEAR"},
			Candidates: []assessment.Candidate{{ID: "offer", ProductID: "product", ValidUntil: now.Add(time.Hour), Schedule: creditcalc.Schedule{Terms: creditcalc.Terms{AmountKopecks: 300_000_000, TermMonths: 12}}}},
		},
	}
	for _, tc := range []struct {
		name                             string
		required                         int64
		wantRecommendation, wantCoverage string
		wantFirstGap                     int64
	}{
		{"independent first stage", 280_000_000, "COUNTER", "FUND_FIRST_STAGE", 0},
		{"entire purchase needed now", 500_000_000, "REVIEW", "DISCUSS_GAP", 200_000_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			minimum = tc.required
			recommendation, _ := adviseAnalyst(input, now)
			coverage, err := calculateCoverage(300_000_000, CoverageInput{Total: 500_000_000, RequiredNow: tc.required})
			if err != nil || recommendation.Action != tc.wantRecommendation || coverage.Action != tc.wantCoverage || coverage.FirstGap != tc.wantFirstGap || coverage.TotalGap != 200_000_000 {
				t.Fatalf("recommendation=%+v coverage=%+v err=%v", recommendation, coverage, err)
			}
		})
	}
}
