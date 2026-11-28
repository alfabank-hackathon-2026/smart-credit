package assistanthelp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistantauth"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

type intentFixture struct {
	pb.UnimplementedAssistantHelpServiceServer
	parts []*pb.QuestionPart
	seen  chan *pb.ParseQuestionRequest
}

func (s *intentFixture) ParseQuestion(_ context.Context, r *pb.ParseQuestionRequest) (*pb.ParseQuestionResponse, error) {
	s.seen <- r
	return &pb.ParseQuestionResponse{Parts: s.parts, ModelVersion: compositionPolicy.ModelVersion}, nil
}

func TestQuestionIntentRequiresCompleteAndApplicableSpans(t *testing.T) {
	for _, q := range []string{"Какой процент в другом банке?", "Что такое ставка?", "Если выручка упадёт, какая будет ставка?", "Какая комиссия за перевод?", "Не показывай ставку"} {
		result := validatedIntentParts(q, []*pb.QuestionPart{{Span: q, Intents: []pb.QuestionIntent{pb.QuestionIntent_QUESTION_INTENT_RATE}}})
		if result != nil {
			t.Errorf("accepted inapplicable rate for %q", q)
		}
	}
	const q = "Назовите сумму предложения, ставку и срок кредита."
	if p := validatedIntentParts(q, []*pb.QuestionPart{{Span: "ставку", Intents: []pb.QuestionIntent{pb.QuestionIntent_QUESTION_INTENT_RATE}}}); p != nil {
		t.Fatal("accepted omitted text")
	}
	if p := validatedIntentParts(q, []*pb.QuestionPart{{Span: q, Intents: []pb.QuestionIntent{999}}}); p != nil {
		t.Fatal("accepted an unknown intent")
	}
	p := validatedIntentParts(q, []*pb.QuestionPart{{Span: q, Intents: []pb.QuestionIntent{pb.QuestionIntent_QUESTION_INTENT_AMOUNT}}})
	if len(p) != 1 || !slices.Equal(p[0].topics, []adviceTopic{offerAmountAdvice, offerRateAdvice, offerTermAdvice}) {
		t.Fatalf("omitted a proven field: %v", p)
	}
	const acceptance = "А если соглашусь, на какой срок кредит?"
	p = validatedIntentParts(acceptance, []*pb.QuestionPart{{Span: acceptance, Intents: []pb.QuestionIntent{pb.QuestionIntent_QUESTION_INTENT_TERM}}})
	if len(p) != 1 || !slices.Equal(p[0].topics, []adviceTopic{offerTermAdvice}) {
		t.Fatalf("ordinary acceptance: %v", p)
	}
}

func TestIntentQualifiersAndDeferredClauses(t *testing.T) {
	type intent = pb.QuestionIntent
	term := pb.QuestionIntent_QUESTION_INTENT_TERM
	expiry := pb.QuestionIntent_QUESTION_INTENT_EXPIRY
	rate := pb.QuestionIntent_QUESTION_INTENT_RATE
	other := pb.QuestionIntent_QUESTION_INTENT_OTHER
	for _, tc := range []struct {
		parts  []*pb.QuestionPart
		topics []adviceTopic
	}{
		{[]*pb.QuestionPart{{Span: "До какого числа мне надо дать согласие", Intents: []intent{expiry}}, {Span: ", а если соглашусь — на какой период растянутся выплаты?", Intents: []intent{term}}}, []adviceTopic{offerExpiryAdvice, offerTermAdvice}},
		{[]*pb.QuestionPart{{Span: "Какая годовая ставка", Intents: []intent{rate}}, {Span: " у моего предложения", Intents: []intent{other}}, {Span: " и что там со сроком?", Intents: []intent{term}}}, []adviceTopic{offerRateAdvice, offerTermClarification}},
		{[]*pb.QuestionPart{{Span: "По моему предложению", Intents: []intent{other}}, {Span: " сколько процентов годовых?", Intents: []intent{rate}}}, []adviceTopic{offerRateAdvice}},
		{[]*pb.QuestionPart{{Span: "Я думал, будет девять миллионов. ", Intents: []intent{pb.QuestionIntent_QUESTION_INTENT_AMOUNT}}, {Span: "Какая же ставка по моему предложению?", Intents: []intent{rate}}}, []adviceTopic{offerRateAdvice}},
		{[]*pb.QuestionPart{{Span: "Выписку получили? ", Intents: []intent{term}}, {Span: "А какая ставка?", Intents: []intent{rate}}}, []adviceTopic{statementReceiptAdvice, offerRateAdvice}},
		{[]*pb.QuestionPart{{Span: "Сколько и под какой процент банк в итоге вписал в моё предложение?", Intents: []intent{pb.QuestionIntent_QUESTION_INTENT_AMOUNT, rate}}}, []adviceTopic{offerAmountAdvice, offerRateAdvice}},
		{[]*pb.QuestionPart{{Span: "Сколько банк готов дать и на какой срок?", Intents: []intent{pb.QuestionIntent_QUESTION_INTENT_AMOUNT, term}}}, []adviceTopic{offerAmountAdvice, offerTermAdvice}},
		{[]*pb.QuestionPart{{Span: "Назовите сумму по этой оферте.", Intents: []intent{rate}}}, []adviceTopic{offerAmountAdvice}},
		{[]*pb.QuestionPart{{Span: "Со статусом непонятно. ", Intents: []intent{pb.QuestionIntent_QUESTION_INTENT_AMBIGUOUS_TERM}}, {Span: "Сколько можно взять?", Intents: []intent{pb.QuestionIntent_QUESTION_INTENT_AMOUNT}}}, []adviceTopic{unrecognizedAdvice, offerAmountAdvice}},
		{[]*pb.QuestionPart{{Span: "Какая комиссия?", Intents: []intent{pb.QuestionIntent_QUESTION_INTENT_EARLY_FEE}}}, []adviceTopic{offerFeeClarification}},
	} {
		var question string
		for _, p := range tc.parts {
			question += p.Span
		}
		if got := cardIntentTopics(validatedIntentParts(question, tc.parts)); !slices.Equal(got, tc.topics) {
			t.Errorf("%q: %v, want %v", question, got, tc.topics)
		}
	}
}

func TestContextCannotConsumeARequest(t *testing.T) {
	const rate = "Какая ставка по предложению?"
	for _, tc := range []struct {
		prefix string
		keep   bool
	}{
		{"Мне надо заложить платёж в бюджет. ", false},
		{"Планирую расходы на следующий месяц. ", false},
		{"Я ожидал, что процент будет ниже. ", false},
		{"У меня уже есть черновик. ", false},
		{"Я коплю на мастерскую. ", false},
		{"Рассматриваю несколько вариантов. ", false},
		{"Мне предстоит ремонт. ", false},
		{"Я хочу получить условия. ", true},
		{"Сравниваю условия двух продуктов. ", false},
		{"У меня уже есть черновик, проверь документы. ", true},
		{"Планирую расходы, уточните сумму. ", true},
		{"Мне надо узнать, сколько денег предложил банк. ", true},
		{"Что значит черновик заявки? ", true},
		{"Покажите, какие нужны документы. ", true},
	} {
		parts := []*pb.QuestionPart{
			{Span: tc.prefix, Intents: []pb.QuestionIntent{pb.QuestionIntent_QUESTION_INTENT_CONTEXT}},
			{Span: rate, Intents: []pb.QuestionIntent{pb.QuestionIntent_QUESTION_INTENT_RATE}},
		}
		got := validatedIntentParts(tc.prefix+rate, parts)
		if len(got) < 1 || len(got) > 2 || (len(got) == 2) != tc.keep || !slices.Equal(got[len(got)-1].topics, []adviceTopic{offerRateAdvice}) {
			t.Errorf("%q: %v", tc.prefix, got)
		}
	}
}

func TestWholeQuestionResolvesAuthorizedCardAndCabinet(t *testing.T) {
	const first = "Как велика предложенная мне сумма?"
	const rest = " И сколько обойдётся досрочный возврат?"
	const question = first + rest
	v := View{
		ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "4", SnapshotKey: "intent", Status: statusOfferAvailable,
		Offer: &pb.OfferContext{Id: "offer", AmountKopecks: 432100000, TermMonths: 19, RateBps: 993, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour)), FinancingMode: financingSingle},
	}
	listener, target := listenAssistantTest(t)
	server := grpc.NewServer()
	fixture := &intentFixture{seen: make(chan *pb.ParseQuestionRequest, 8), parts: []*pb.QuestionPart{
		{Span: first, Intents: []pb.QuestionIntent{pb.QuestionIntent_QUESTION_INTENT_AMOUNT}},
		{Span: rest, Intents: []pb.QuestionIntent{pb.QuestionIntent_QUESTION_INTENT_EARLY_FEE}},
	}}
	pb.RegisterAssistantHelpServiceServer(server, fixture)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	for _, role := range []pb.Audience{pb.Audience_AUDIENCE_CLIENT, pb.Audience_AUDIENCE_ANALYST} {
		c := Context(v, role, time.Now())
		raw, _ := json.Marshal(SelectionRequest{ContextID: c.ContextId, SourceRevision: v.Revision, CatalogVersion: CatalogVersion, Mode: modeQuestion, Detail: "CONCISE", Question: question})
		w := httptest.NewRecorder()
		ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/help", bytes.NewReader(raw)), target, role, allowTestRead, func(_ context.Context, s HelpScope) (View, error) {
			if !s.NeedsOffer() || s.Financial || s.Requirements {
				t.Fatalf("incorrect source scope: %+v", s)
			}
			return v, nil
		})
		var resp pb.HelpResponse
		if w.Code != 200 || protojson.Unmarshal(w.Body.Bytes(), &resp) != nil || !strings.Contains(w.Body.String(), "4 321 000") || !strings.Contains(w.Body.String(), "досрочное погашение") || resp.Source != pb.ResponseSource_RESPONSE_SOURCE_TEMPLATE {
			t.Fatalf("card HTTP %d: %s", w.Code, w.Body)
		}
		raw, _ = json.Marshal(map[string]string{"question": question})
		r := httptest.NewRequest(http.MethodPost, "/help", bytes.NewReader(raw))
		r = r.WithContext(assistantauth.WithCheck(r.Context(), "test", allowTestRead))
		w = httptest.NewRecorder()
		ServeCabinet(w, r, target, strings.TrimPrefix(role.String(), "AUDIENCE_"))
		var cabinet struct{ Parts []cabinetPart }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &cabinet) != nil || len(cabinet.Parts) != 2 || cabinet.Parts[0].Kind != "application" || cabinet.Parts[1].Kind != "application" || strings.Contains(w.Body.String(), "4 321 000") {
			t.Fatalf("cabinet HTTP %d: %s", w.Code, w.Body)
		}
		for range 2 {
			select {
			case req := <-fixture.seen:
				if req.Question != question || req.Audience != role {
					t.Fatalf("unexpected parser input: %v", req)
				}
			default:
				t.Fatal("expected one whole-question call per surface")
			}
		}
	}
}

// A delayed intent RPC consumes part of the subsequent composition RPC's
// budget. Owner reads and final authorization use the caller's original context.
type intentBudgetFixture struct {
	pb.UnimplementedAssistantHelpServiceServer
	deadlines chan time.Time
}

func (s *intentBudgetFixture) ParseQuestion(ctx context.Context, _ *pb.ParseQuestionRequest) (*pb.ParseQuestionResponse, error) {
	deadline, _ := ctx.Deadline()
	s.deadlines <- deadline
	select {
	case <-time.After(80 * time.Millisecond):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return &pb.ParseQuestionResponse{}, nil
}

func (s *intentBudgetFixture) Help(ctx context.Context, _ *pb.HelpRequest) (*pb.HelpResponse, error) {
	deadline, _ := ctx.Deadline()
	s.deadlines <- deadline
	return nil, context.DeadlineExceeded
}

func TestCardRPCsShareBudgetAndOwnersKeepHTTPContext(t *testing.T) {
	t.Setenv("ASSISTANT_HELP_TIMEOUT", "2s")
	v := View{
		ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "4", SnapshotKey: "budget", Status: statusOfferAvailable, RequirementsPlan: advisorCashFlow(),
		Offer: &pb.OfferContext{Id: "offer", AmountKopecks: 432100000, FinancingMode: financingSingle, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour))},
	}
	listener, target := listenAssistantTest(t)
	server := grpc.NewServer()
	fixture := &intentBudgetFixture{deadlines: make(chan time.Time, 2)}
	pb.RegisterAssistantHelpServiceServer(server, fixture)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	const question = "Какую сумму банк предложил и какие документы нужны?"
	c := Context(v, pb.Audience_AUDIENCE_CLIENT, time.Now())
	body, err := json.Marshal(SelectionRequest{ContextID: c.ContextId, SourceRevision: v.Revision, CatalogVersion: CatalogVersion, Mode: modeQuestion, Detail: "CONCISE", Question: question})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	assertOwnerContext := func(ctx context.Context) {
		if _, limited := ctx.Deadline(); limited {
			t.Fatal("access check received the model deadline")
		}
	}
	ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/help", bytes.NewReader(body)), target, pb.Audience_AUDIENCE_CLIENT, func(ctx context.Context) error {
		assertOwnerContext(ctx)
		return nil
	}, func(ctx context.Context, _ HelpScope) (View, error) {
		assertOwnerContext(ctx)
		return v, nil
	})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "4 321 000") || len(fixture.deadlines) != 2 {
		t.Fatalf("calls %d, HTTP %d: %s", len(fixture.deadlines), w.Code, w.Body)
	}
	parseEnd, helpEnd := <-fixture.deadlines, <-fixture.deadlines
	if parseEnd.IsZero() || helpEnd.IsZero() || helpEnd.After(parseEnd.Add(20*time.Millisecond)) {
		t.Fatalf("deadlines grew between model calls: %v -> %v", parseEnd, helpEnd)
	}
}
