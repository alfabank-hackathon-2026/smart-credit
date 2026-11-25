package assistanthelp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/creditcalc"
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
