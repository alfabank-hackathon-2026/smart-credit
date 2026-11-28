package assistanthelp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/creditcalc"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

func TestPythonGoParity(t *testing.T) {
	data, err := os.ReadFile("testdata/parity.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct {
		ID            string
		Now           time.Time
		Request       json.RawMessage
		Operation     string
		Reason        string
		Plan          json.RawMessage
		Expected      json.RawMessage
		ExpectedError string   `json:"expected_error"`
		IDs           []string `json:"expected_statement_ids"`
	}
	if err = json.Unmarshal(data, &fixtures); err != nil {
		t.Fatal(err)
	}
	if len(fixtures) != 30 {
		t.Fatalf("want 30 full fixtures, got %d", len(fixtures))
	}
	for _, f := range fixtures {
		t.Run(f.ID, func(t *testing.T) {
			var request pb.HelpRequest
			if err = protojson.Unmarshal(f.Request, &request); err != nil {
				t.Fatal(err)
			}
			if f.ExpectedError != "" {
				if err := Validate(&request, f.Now); err == nil || err.Error() != f.ExpectedError {
					t.Fatalf("validation=%v want %s", err, f.ExpectedError)
				}
				return
			}
			var got *pb.HelpResponse
			var e error
			if f.Operation == "render" {
				var plan struct {
					Status string
					Blocks []struct {
						Kind       string
						Selections []struct {
							StatementID string `json:"statement_id"`
							VariantID   string `json:"variant_id"`
						}
					}
				}
				if e = json.Unmarshal(f.Plan, &plan); e != nil {
					t.Fatal(e)
				}
				p := &pb.AnswerPlan{Status: pb.AnswerStatus(pb.AnswerStatus_value["ANSWER_STATUS_"+plan.Status])}
				for _, b := range plan.Blocks {
					block := &pb.PlanBlock{Kind: pb.BlockKind(pb.BlockKind_value["BLOCK_KIND_"+b.Kind])}
					for _, s := range b.Selections {
						block.Selections = append(block.Selections, &pb.Selection{StatementId: s.StatementID, VariantId: s.VariantID})
					}
					p.Blocks = append(p.Blocks, block)
				}
				got, e = Render(&request, p, pb.ResponseSource_RESPONSE_SOURCE_MODEL, "qwen2.5:7b", pb.FallbackReason_FALLBACK_REASON_NONE, f.Now)
			} else {
				got, e = Fallback(&request, pb.FallbackReason(pb.FallbackReason_value["FALLBACK_REASON_"+f.Reason]), f.Now)
			}
			if e != nil {
				t.Fatal(e)
			}
			var expected pb.HelpResponse
			if e = protojson.Unmarshal(f.Expected, &expected); e != nil {
				t.Fatal(e)
			}
			if !proto.Equal(got, &expected) {
				t.Fatalf("Go/Python mismatch:\nGo %s\nPython %s", protojson.Format(got), protojson.Format(&expected))
			}
			ids := []string{}
			for _, b := range got.Blocks {
				for _, s := range b.Items {
					if s.StatementId != "" {
						ids = append(ids, s.StatementId)
					}
				}
			}
			if !reflect.DeepEqual(ids, f.IDs) {
				t.Fatalf("unexpected approved statements: %v", ids)
			}
		})
	}
}

func TestHelpRejectsStalePostInferenceAndIncompatibleCatalog(t *testing.T) {
	now := time.Now().UTC()
	v := View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "generation:1", Status: "MANUAL_REVIEW", NextStep: "Откройте заявку"}
	c := Context(v, pb.Audience_AUDIENCE_CLIENT, now)
	body, _ := json.Marshal(SelectionRequest{ContextID: c.ContextId, SourceRevision: c.SourceRevision, CatalogVersion: CatalogVersion, Mode: "NEXT_STEP", Detail: "CONCISE"})
	calls := 0
	load := func(context.Context, HelpScope) (View, error) {
		calls++
		out := v
		if calls == 2 {
			out.Revision = "generation:2"
		}
		return out, nil
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/help", strings.NewReader(string(body)))
	ServeHTTP(w, r, "", pb.Audience_AUDIENCE_CLIENT, allowTestRead, load)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "CONTEXT_STALE") {
		t.Fatalf("stale result delivered: %d %s", w.Code, w.Body)
	}
	body = []byte(strings.ReplaceAll(string(body), CatalogVersion, "unknown-catalog"))
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/help", strings.NewReader(string(body)))
	ServeHTTP(w, r, "", pb.Audience_AUDIENCE_CLIENT, allowTestRead, func(context.Context, HelpScope) (View, error) { return v, nil })
	if w.Code != 409 || !strings.Contains(w.Body.String(), "UNSUPPORTED_CATALOG_VERSION") {
		t.Fatalf("unknown catalogue fallback: %d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodGet, "/help", nil)
	ServeHTTP(w, r, "", pb.Audience_AUDIENCE_CLIENT, allowTestRead, func(context.Context, HelpScope) (View, error) { return View{}, ErrNotVisible })
	if w.Code != 404 {
		t.Fatalf("unauthorized source status=%d", w.Code)
	}
}

func TestRendererNeverAcceptsUnknownStatementOrCompanionCycle(t *testing.T) {
	now := time.Now().UTC()
	c := Context(View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "1", Status: "DRAFT"}, pb.Audience_AUDIENCE_CLIENT, now)
	r := &pb.HelpRequest{RequestId: "11111111-1111-4111-8111-111111111111", Context: c, Mode: pb.HelpMode_HELP_MODE_NEXT_STEP, Detail: pb.Detail_DETAIL_CONCISE, Locale: "ru-RU"}
	p := &pb.AnswerPlan{Status: pb.AnswerStatus_ANSWER_STATUS_ANSWERED, Blocks: []*pb.PlanBlock{{Kind: pb.BlockKind_BLOCK_KIND_DETAILS, Selections: []*pb.Selection{{StatementId: "invented", VariantId: "concise"}}}}}
	if _, err := Render(r, p, pb.ResponseSource_RESPONSE_SOURCE_MODEL, "evil", pb.FallbackReason_FALLBACK_REASON_NONE, now); err == nil {
		t.Fatal("accepted invented statement")
	}
	c.Statements[0].CompanionIds = []string{c.Statements[0].Id}
	if err := Validate(r, now); err == nil {
		t.Fatal("accepted companion cycle")
	}
}

func TestGeneratedContextContainsSafeSourceFactsAndNavigation(t *testing.T) {
	now := time.Now().UTC()
	v := View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "bank:12:1:2", Status: "OFFER_AVAILABLE", NextStep: "Откройте оферту", Checks: &assessment.CheckResult{Sources: []assessment.Source{{ID: "registry", Kind: "REGISTRY", Role: "BORROWER", Status: "UNAVAILABLE", Match: "EXACT", Conclusion: "REVIEW"}}}}
	for _, audience := range []pb.Audience{pb.Audience_AUDIENCE_ANALYST, pb.Audience_AUDIENCE_CLIENT} {
		c := Context(v, audience, now)
		r := &pb.HelpRequest{RequestId: "11111111-1111-4111-8111-111111111111", Context: c, Mode: pb.HelpMode_HELP_MODE_DECISION, Detail: pb.Detail_DETAIL_CONCISE, Locale: "ru-RU"}
		if err := Validate(r, now); err != nil {
			t.Fatal(err)
		}
		answer, err := Fallback(r, pb.FallbackReason_FALLBACK_REASON_MODEL_UNAVAILABLE, now)
		if err != nil {
			t.Fatal(err)
		}
		if len(answer.Actions) != 1 || answer.Actions[0].Kind != pb.ActionKind_ACTION_KIND_OPEN_OFFER {
			t.Fatalf("unexpected actions: %v", answer.Actions)
		}
		hasSource := false
		for _, s := range c.Statements {
			if s.TargetId == "source:0" {
				hasSource = true
			}
		}
		if hasSource != (audience == pb.Audience_AUDIENCE_ANALYST) {
			t.Fatal("source facts leaked or missing")
		}
	}
}

func TestContextCannotRenewAssessmentExpiry(t *testing.T) {
	now := time.Now().UTC()
	expiry := now.Add(10 * time.Second)
	v := View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "case:1", Public: &assessment.PublicResult{ID: "calc", ValidUntil: expiry}}
	c := Context(v, pb.Audience_AUDIENCE_CLIENT, now)
	if !c.ValidUntil.AsTime().Equal(expiry) {
		t.Fatal("help renewed source expiry")
	}
	expired := Context(v, pb.Audience_AUDIENCE_CLIENT, expiry.Add(time.Second))
	if expired.Freshness != pb.Freshness_FRESHNESS_STALE {
		t.Fatal("expired assessment considered current")
	}
}

func TestDecisionStatementNamesStatusInRussianWithPublicReason(t *testing.T) {
	v := View{
		ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "client:3:4", Status: "REJECTED",
		Reason: "Банк не может предложить кредит по действующим условиям продукта.",
	}
	c := Context(v, pb.Audience_AUDIENCE_CLIENT, time.Now().UTC())
	for _, s := range c.Statements {
		if s.TargetId != "decision" {
			continue
		}
		text := s.Variants[0].Text
		if strings.Contains(text, "REJECTED") || !strings.Contains(text, "«отказ»") || !strings.Contains(text, v.Reason) || strings.Contains(text, "Откройте карточку") {
			t.Fatalf("decision statement = %q", text)
		}
		return
	}
	t.Fatal("decision statement missing")
}

func TestQuestionFallbackExplainsSmallerAmount(t *testing.T) {
	now := time.Now().UTC()
	view := View{
		ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "client:5:2", Status: "UNDER_REVIEW",
		Public: &assessment.PublicResult{
			ID: "calc-1", ValidUntil: now.Add(30 * time.Second),
			Candidates: []assessment.Candidate{{
				ID: "option-1", ProductName: "Демо: денежный поток",
				Schedule:             creditcalc.Schedule{Terms: creditcalc.Terms{AmountKopecks: 275100000, TermMonths: 36, RateBPS: 1600}, PaymentKopecks: 9671700, TotalPaymentKopecks: 348181194},
				UncoveredNeedKopecks: 224900000,
			}},
		},
	}
	request := &pb.HelpRequest{
		RequestId: "11111111-1111-4111-8111-111111111111", Context: Context(view, pb.Audience_AUDIENCE_CLIENT, now),
		Mode: pb.HelpMode_HELP_MODE_QUESTION, Detail: pb.Detail_DETAIL_DETAILED, Locale: "ru-RU", Question: "Почему сумма меньше запрошенной?",
	}
	answer, err := Fallback(request, pb.FallbackReason_FALLBACK_REASON_MODEL_TIMEOUT, now)
	if err != nil {
		t.Fatal(err)
	}
	texts := []string{}
	for _, block := range answer.Blocks {
		for _, item := range block.Items {
			texts = append(texts, item.Text)
		}
	}
	joined := strings.Join(texts, " ")
	if answer.Status != pb.AnswerStatus_ANSWER_STATUS_ANSWERED || !strings.Contains(joined, "не всю запрошенную сумму") ||
		!strings.Contains(joined, "2 249 000,00 руб.") || strings.Contains(joined, "Уточните, какой пункт") {
		t.Fatalf("fallback did not answer amount question: %s", joined)
	}
}

func TestAnalystContextUsesReadableLabels(t *testing.T) {
	now := time.Now().UTC()
	view := View{
		ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "bank:5:2", Status: "MANUAL_REVIEW",
		Risk:   &assessment.RiskResult{Factors: []assessment.Factor{{ID: "customer_concentration", Value: 1500, Unit: "BASIS_POINTS", Points: 250, MaxPoints: 250, PeriodFrom: "2025-10-01", PeriodTo: "2026-09-30"}}},
		Checks: &assessment.CheckResult{Sources: []assessment.Source{{ID: "registry", Kind: "REGISTRY", Role: "BORROWER", Status: "SUCCESS", Match: "EXACT", Conclusion: "CLEAR"}}},
	}
	context := Context(view, pb.Audience_AUDIENCE_ANALYST, now)
	if got := context.Statements[0].Variants[0].Text; !strings.Contains(got, "Проверьте оценку") {
		t.Fatalf("analyst next step = %q", got)
	}
	for _, statement := range context.Statements {
		text := statement.Variants[0].Text
		for _, code := range []string{"customer_concentration", "BASIS_POINTS", "REGISTRY", "BORROWER", "SUCCESS", "EXACT", "CLEAR"} {
			if strings.Contains(text, code) {
				t.Fatalf("technical code %q leaked in %q", code, text)
			}
		}
	}
	if got := statusLabel("NEW_UNKNOWN_STATUS"); strings.Contains(got, "NEW_UNKNOWN_STATUS") {
		t.Fatalf("unknown status leaked: %q", got)
	}
}

func TestClientConciseCaveatPreservesPendingWarning(t *testing.T) {
	c := Context(View{ApplicationID: "test", Revision: "r1", Status: "UNDER_REVIEW", Pending: true}, pb.Audience_AUDIENCE_CLIENT, time.Now())
	var concise, detailed string
	for _, statement := range c.Statements {
		if statement.Id == "limitations" {
			for _, variant := range statement.Variants {
				if variant.Id == "concise" {
					concise = variant.Text
				}
				if variant.Id == "detailed" {
					detailed = variant.Text
				}
			}
		}
	}
	if len(concise) >= len(detailed) || !strings.Contains(concise, "обновляется") {
		t.Fatalf("concise=%q detailed=%q", concise, detailed)
	}
	for _, action := range c.Actions {
		if action.Kind == pb.ActionKind_ACTION_KIND_OPEN_PROFILE {
			t.Fatal("waiting client should not be sent to edit profile")
		}
	}
}
