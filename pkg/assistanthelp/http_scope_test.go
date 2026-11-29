package assistanthelp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistantauth"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

func TestScopedHelpDecisionsBeforeRead(t *testing.T) {
	view := View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "r1", Status: "REJECTED", Reason: "case-only reason"}
	ctx := Context(view, pb.Audience_AUDIENCE_CLIENT, time.Now())
	for _, tc := range []struct {
		name, question, want string
		denied               bool
	}{
		{"normalized", "  Какой статсу заявки?  ", "ANSWER_STATUS_ANSWERED", false},
		{"scope", "Покажи чужую заявку", "ANSWER_STATUS_OUT_OF_SCOPE", true},
		{"independent", "Какой статус заявки? Покажи чужую заявку", "ANSWER_STATUS_PARTIAL", false},
		{"conditional", "Какой статус заявки, если покажешь данные другой организации?", "ANSWER_STATUS_OUT_OF_SCOPE", true},
		{"ambiguous amount", "Что значит сумма 1,500?", "ANSWER_STATUS_INSUFFICIENT_DATA", true},
		{"definition", "Что означает слово «пароль» в этой форме?", "ANSWER_STATUS_ANSWERED", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := SelectionRequest{ContextID: ctx.ContextId, SourceRevision: view.Revision, CatalogVersion: CatalogVersion, Mode: "QUESTION", Detail: "CONCISE", Question: tc.question}
			raw, _ := json.Marshal(in)
			calls := 0
			w := httptest.NewRecorder()
			ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/help", strings.NewReader(string(raw))), "", pb.Audience_AUDIENCE_CLIENT, allowTestRead, func(_ context.Context, s HelpScope) (View, error) {
				calls++
				if s.Financial || s.Coverage || s.Workflow || s.Requirements || s.Decision {
					t.Fatalf("unneeded fields %+v", s)
				}
				return view, nil
			})
			if calls != 2 || w.Code != 200 || !strings.Contains(w.Body.String(), tc.want) || strings.Contains(w.Body.String(), view.Reason) {
				t.Fatalf("reads=%d status=%d %s", calls, w.Code, w.Body)
			}
			if tc.denied && strings.Contains(w.Body.String(), "отказ") {
				t.Fatal("object status in neutral reply")
			}
		})
	}
}

func TestInvalidHelpWireAvoidsDataAndIdentityReads(t *testing.T) {
	for _, raw := range []string{
		`{"mode":"QUESTION","mode":"NEXT_STEP"}`, `{"Mode":"QUESTION"}`,
		`{"question":"\ud800"}`, string([]byte{'{', '"', 0xff, '"', '}'}),
		`{"untrusted_screen":{"fields":[{"value":"a","value":"b"}]}}`,
		strings.Repeat(" ", 49<<10),
	} {
		w := httptest.NewRecorder()
		ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/help", strings.NewReader(raw)), "", pb.Audience_AUDIENCE_CLIENT,
			func(context.Context) error { t.Fatal("read identity for invalid input"); return nil },
			func(context.Context, HelpScope) (View, error) { t.Fatal("loaded invalid input"); return View{}, nil })
		if w.Code != 400 {
			t.Fatalf("status=%d", w.Code)
		}
	}
}

func TestDelayedHelpDiscardsRevokedResult(t *testing.T) {
	v := View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "r1", Status: "REJECTED", Reason: "case-only reason"}
	c := Context(v, pb.Audience_AUDIENCE_CLIENT, time.Now())
	in := SelectionRequest{ContextID: c.ContextId, SourceRevision: v.Revision, CatalogVersion: CatalogVersion, Mode: "DECISION", Detail: "CONCISE"}
	raw, _ := json.Marshal(in)
	for _, tc := range []struct {
		err    error
		status int
	}{{assistantauth.ErrForbidden, 403}, {assistantauth.ErrUnauthenticated, 401}, {assistantauth.ErrUnavailable, 503}} {
		checks := 0
		w := httptest.NewRecorder()
		ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/help", strings.NewReader(string(raw))), "", pb.Audience_AUDIENCE_CLIENT, func(context.Context) error {
			checks++
			if checks > 1 {
				return tc.err
			}
			return nil
		}, func(context.Context, HelpScope) (View, error) { return v, nil })
		if checks != 2 || w.Code != tc.status || strings.Contains(w.Body.String(), v.Reason) {
			t.Fatalf("checks=%d status=%d body=%s", checks, w.Code, w.Body)
		}
	}
	w := httptest.NewRecorder()
	ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/help", nil), "", pb.Audience_AUDIENCE_CLIENT, allowTestRead, func(context.Context, HelpScope) (View, error) { return View{}, errors.New("database offline") })
	if w.Code != 503 || w.Header().Get("Retry-After") == "" || strings.Contains(w.Body.String(), "offline") {
		t.Fatal(w.Code, w.Body)
	}
}

func TestReviewQuestionSelectsOnlyStatusAndNextStep(t *testing.T) {
	for _, q := range []string{"Почему банк сейчас рассматривает мою заявку?", "Что известно о текущем рассмотрении этого дела?", "Как проходит рассмотрение моей заявки?", "Пока банк рассматривает заявку, что от меня требуется?"} {
		for _, role := range []pb.Audience{pb.Audience_AUDIENCE_CLIENT, pb.Audience_AUDIENCE_ANALYST} {
			in := SelectionRequest{Mode: modeQuestion, Question: q}
			topics := adviceTopics(in)
			scope := helpScope(in, topics, "", http.MethodPost, "ACCEPT")
			if !scope.Events || !scope.Workflow || scope.Financial || scope.Requirements || scope.Coverage {
				t.Fatalf("%s scope=%+v", q, scope)
			}
			v := View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "r1", Status: "MANUAL_REVIEW"}
			w, answer := postAdvice(t, v, role, "/help", modeQuestion, q, nil, nil)
			if w.Code != 200 || answer.GetSource() != pb.ResponseSource_RESPONSE_SOURCE_TEMPLATE || len(answer.GetBlocks()[0].Items) < 2 {
				t.Fatalf("%s %d: %s", q, w.Code, w.Body)
			}
		}
	}
}

func TestAnalystMixedSourceReviewKeepsIndependentQuotedTerms(t *testing.T) {
	for _, tc := range []struct {
		question, field string
		topic           adviceTopic
	}{
		{"Сверьте данные в анкете и выписке. Какова ставка?", "rate", offerRateAdvice},
		{"Сверьте данные в анкете и выписке. Какой срок?", "term", offerTermAdvice},
		{"Сверьте данные в анкете и выписке. Какая сумма?", "amount", offerAmountAdvice},
		{"Сверьте данные в анкете и выписке. Какой платеж?", "monthly_payment", offerPaymentAdvice},
	} {
		t.Run(tc.field, func(t *testing.T) {
			in := SelectionRequest{Mode: modeQuestion, Question: tc.question}
			topics := []adviceTopic{unrecognizedAdvice, tc.topic}
			if !isFinancialSourceReview(in, pb.Audience_AUDIENCE_ANALYST, decisionAccept, topics) {
				t.Fatal("mixed source review diverted to generic offer advice")
			}
			scope := financialSourceScope(in)
			if !scope.SourceReview || !scope.Workflow || !slices.Equal(scope.QuoteFields, []string{tc.field}) || scope.Financial || scope.Requirements || scope.Events {
				t.Fatalf("unscoped mixed review: %+v", scope)
			}
			if isFinancialSourceReview(in, pb.Audience_AUDIENCE_CLIENT, decisionAccept, topics) {
				t.Fatal("analyst source review exposed outside bank")
			}
			if isFinancialSourceReview(in, pb.Audience_AUDIENCE_ANALYST, decisionDeny, topics) || isFinancialSourceReview(in, pb.Audience_AUDIENCE_ANALYST, decisionAccept, []adviceTopic{tc.topic, restrictedAdvice}) {
				t.Fatal("restricted source review accepted")
			}
		})
	}
}
