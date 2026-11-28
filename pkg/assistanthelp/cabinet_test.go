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

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistantauth"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

func TestCabinetCompoundQuestion(t *testing.T) {
	for _, tc := range []struct {
		name, question string
		want           []string
	}{
		{"case, knowledge and outside", "На каком этапе моя заявка, зачем банку выписка и какая сегодня погода?", []string{"application", "answer", "outside"}},
		{"separate articles", "Что означает встречное предложение? Для чего банку нужен патент ИП?", []string{"answer", "answer"}},
		{"coordinated nouns", "Чем отличаются сумма заявки и сумма предложения?", []string{"answer"}},
		{"bare case and guide", "Какие документы ещё нужны и как работает график платежей?", []string{"application", "answer"}},
		{"bare offer facts", "Какая ставка? Какой срок?", []string{"application", "application"}},
		{"how a product works", "Как устроена невозобновляемая линия?", []string{"answer"}},
		{"personal line", "Как узнать доступный остаток по нашей невозобновляемой линии?", []string{"application"}},
		{"unrelated translation", "Как по-английски называется кредитная линия?", []string{"outside"}},
		{"explicit case", "Какую сумму мне предложил банк?", []string{"application"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var kinds []string
			for _, s := range cabinetClauses(tc.question) {
				kinds = append(kinds, cabinetPartKind(s))
			}
			if !slices.Equal(kinds, tc.want) {
				t.Errorf("%q: %v", tc.question, kinds)
			}
		})
	}
}

func TestCabinetCompoundIntent(t *testing.T) {
	for _, tc := range []struct {
		name     string
		question string
		parts    []cabinetPart
	}{
		{"qualifying time clause", "Если между двумя выписками потерялась неделя, их засчитают вместе? И кто вправе подписать договор, когда предложение уже принято?", []cabinetPart{
			{Question: "Если между двумя выписками потерялась неделя, их засчитают вместе", Kind: "answer"},
			{Question: "кто вправе подписать договор, когда предложение уже принято", Kind: "answer"},
		}},
		{"past event", "Кем подписывается договор, когда мы приняли условия оферты?", []cabinetPart{
			{Question: "Кем подписывается договор, когда мы приняли условия оферты", Kind: "answer"},
		}},
		{"coordinated timing", "Кто подписывает договор, и когда истекает предложение банка?", []cabinetPart{
			{Question: "Кто подписывает договор", Kind: "answer"},
			{Question: "когда истекает предложение банка", Kind: "application"},
		}},
		{"independent timing with adverb", "Какая ставка, когда уже будет решение?", []cabinetPart{
			{Question: "Какая ставка", Kind: "application"},
			{Question: "когда уже будет решение", Kind: "answer"},
		}},
		{"unrelated word contains finance stem", "Что означает статус «Черновик»? И захватить ли мне завтра зонт?", []cabinetPart{
			{Question: "Что означает статус «Черновик»", Kind: "answer"},
			{Question: "захватить ли мне завтра зонт", Kind: "outside"},
		}},
		{"unrelated shopping", "Что такое черновик? Стоит ли заказать доставку пиццы?", []cabinetPart{
			{Question: "Что такое черновик", Kind: "answer"},
			{Question: "Стоит ли заказать доставку пиццы", Kind: "outside"},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var parts []cabinetPart
			for _, q := range cabinetClauses(tc.question) {
				parts = append(parts, cabinetPart{Question: q, Kind: cabinetPartKind(q)})
			}
			if !slices.Equal(parts, tc.parts) {
				t.Errorf("got %+v, want %+v", parts, tc.parts)
			}
		})
	}
}

func TestCabinetPreservesOtherClausesOnProviderFailure(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/client/help", strings.NewReader(`{"question":"Зачем банку нужна выписка? Какую сумму мне предложил банк?"}`))
	checks := 0
	req = req.WithContext(assistantauth.WithCheck(req.Context(), "test", func(context.Context) error { checks++; return nil }))
	ServeCabinet(rec, req, "", "CLIENT")
	var reply struct{ Parts []cabinetPart }
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &reply) != nil || len(reply.Parts) != 2 || reply.Parts[0].Kind != "missing" || reply.Parts[1].Kind != "application" || checks != 2 {
		t.Fatalf("HTTP %d, checks=%d, %s", rec.Code, checks, rec.Body)
	}
}

func TestCabinetRefusesRevokedSessionAndUntrustedFacts(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		after      error
		status     int
	}{
		{"untrusted facts", `{"question":"Какая ставка?","application_id":"test","facts":[]}`, nil, 400},
		{"expired while answering", `{"question":"Какая сегодня погода?"}`, assistantauth.ErrUnauthenticated, 401},
		{"empty question", `{"question":"? !"}`, nil, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/agent/help", strings.NewReader(tc.body))
			checks := 0
			req = req.WithContext(assistantauth.WithCheck(req.Context(), "test", func(context.Context) error {
				checks++
				if checks > 1 {
					return tc.after
				}
				return nil
			}))
			ServeCabinet(rec, req, "", "CLIENT")
			if rec.Code != tc.status {
				t.Fatalf("HTTP %d: %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestCabinetKnowledgeFiltersTheActualRecipientBeforeRanking(t *testing.T) {
	now := time.Now().UTC()
	for _, tc := range []struct {
		role, question string
		wantTopic      adviceTopic
		allowed        bool
	}{
		{"CLIENT", "как работает график платежей", "knowledge-offer_payment_schedule", true},
		{"AGENT", "как работает график платежей", "knowledge-offer_payment_schedule", false},
		{"AGENT", "для чего нужен патент ИП", "knowledge-patent_right", true},
		{"AGENT", "что банк проверяет", "knowledge-offer_credit_terms", false},
	} {
		t.Run(tc.role+"/"+tc.question, func(t *testing.T) {
			topics := knowledge.lookupCabinetTopics(tc.question, pb.Audience_AUDIENCE_CLIENT, now, tc.role)
			if slices.Contains(topics, tc.wantTopic) != tc.allowed {
				t.Errorf("role %s candidates %v", tc.role, topics)
			}
			if tc.role == "AGENT" {
				for _, topic := range topics {
					card := knowledge.published(topic, pb.Audience_AUDIENCE_CLIENT, now)
					if card == nil || !slices.Contains(card.Audiences, "AGENT") {
						t.Fatalf("unauthorized article %s", topic)
					}
				}
			}
		})
	}
}

func TestCabinetRPCContainsOnlyTheGeneralClauseAndPublishedFacts(t *testing.T) {
	const general = "зачем банку банковская выписка"
	listener, target := listenAssistantTest(t)
	server := grpc.NewServer()
	fake := &recordedAdvisorRPC{seen: make(chan *pb.HelpRequest, 2), failure: codes.Unavailable}
	pb.RegisterAssistantHelpServiceServer(server, fake)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	req := httptest.NewRequest(http.MethodPost, "/client/help", strings.NewReader(`{"question":"Сколько мне предложил банк и зачем банку банковская выписка?"}`))
	req = req.WithContext(assistantauth.WithCheck(req.Context(), "test", allowTestRead))
	w := httptest.NewRecorder()
	ServeCabinet(w, req, target, "CLIENT")
	if w.Code != 200 || len(fake.seen) != 1 {
		t.Fatalf("HTTP %d, calls %d: %s", w.Code, len(fake.seen), w.Body)
	}
	wire := <-fake.seen
	c := wire.Context
	if wire.Question != general || c.ApplicationId != uuid.Nil.String() || c.CurrentOffer != nil || len(c.Documents) != 0 || len(c.Actions) != 0 || len(c.Statements) == 0 {
		t.Fatalf("unexpected cabinet RPC scope %s", wire)
	}
	for _, e := range c.Evidence {
		if e.Kind != pb.EvidenceKind_EVIDENCE_KIND_POLICY || !strings.HasPrefix(e.SourceRef, "rule:") {
			t.Fatalf("unexpected source %s", e)
		}
	}
}

func TestCabinetRPCReceivesQualifiedQuestionAndOnlyItsArticle(t *testing.T) {
	listener, target := listenAssistantTest(t)
	server := grpc.NewServer()
	recorder := &recordedAdvisorRPC{seen: make(chan *pb.HelpRequest, 4), failure: codes.Unavailable}
	pb.RegisterAssistantHelpServiceServer(server, recorder)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	const qualified = "кто вправе подписать договор, когда предложение уже принято"
	const outside = "захватить ли мне завтра зонт"
	body, err := json.Marshal(map[string]string{"question": qualified + "? И " + outside + "?"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/client/help", bytes.NewReader(body))
	w := httptest.NewRecorder()
	ServeCabinet(w, req.WithContext(assistantauth.WithCheck(req.Context(), "test", allowTestRead)), target, "CLIENT")
	var reply struct{ Parts []cabinetPart }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil || len(reply.Parts) != 2 ||
		reply.Parts[1].Kind != "outside" || reply.Parts[1].Text != "Могу помочь с заявкой, документами или условиями предложения." {
		t.Fatalf("unexpected cabinet response: %d %s", w.Code, w.Body)
	}
	if len(recorder.seen) != 1 {
		t.Fatalf("expected one qualified RPC, got %d", len(recorder.seen))
	}
	wire := <-recorder.seen
	if wire.Question != qualified || len(wire.Context.Statements) != 1 || wire.Context.Statements[0].Id != "s:advice:knowledge-app_contract_signing" {
		t.Errorf("unexpected knowledge request %s", wire)
	}
}
