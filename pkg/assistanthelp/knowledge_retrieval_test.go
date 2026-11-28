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
	"google.golang.org/grpc/codes"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistantauth"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

// Inspect the candidates that actually cross the provider boundary. An
// unavailable provider isolates retrieval from generation and verification.
func TestArticleRetrievalThroughHTTP(t *testing.T) {
	listener, target := listenAssistantTest(t)
	server := grpc.NewServer()
	recorder := &recordedAdvisorRPC{seen: make(chan *pb.HelpRequest, 10), failure: codes.Unavailable}
	pb.RegisterAssistantHelpServiceServer(server, recorder)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	v := View{
		ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "8", SnapshotKey: "retrieval",
		Status: statusOfferAvailable, RequirementsPlan: advisorCashFlow(),
	}
	for _, tc := range []struct {
		id, question, sources string
		agent                 bool
	}{
		{"R01", "Если возвращать уже полученные транши, будет ли пополняться доступная сумма по невозобновляемой линии?", "offer_line_limit", false},
		{"R02", "Разрешается ли подтвердить предложение банка уже после окончания срока для ответа?", "offer_response_expiry", false},
		{"R03", "Подойдут ли банковские выписки за несколько отрезков времени, если между ними пропущена неделя?", "doc_statement_parts", true},
		{"R04", "Как понять, к какой строке требований относится загруженный файл?", "doc_requirement_match", true},
		{"R05", "Что меня ждёт после согласия на предложенные условия, кто сможет подписать договор?", "app_contract_signing", false},
		{"R06", "Кто вправе направить на рассмотрение сохранённый черновик?", "app_draft_submission", true},
		{"R07", "Когда просят прислать уточнения, где посмотреть, что дослать?", "app_information_request", true},
		{"R08", "Что входит в платёж по приложенному графику погашения?", "offer_payment_schedule", false},
		{"R09", "По патенту предпринимателя на какую дату сверяют его действие?", "patent_right", true},
		{"R10", "С какой целью банку сведения об оборотах на расчётном счёте?", "cash_flow", true},
		{"R11", "Для чего при рассмотрении сравнивают отчётность с заявленными результатами фирмы?", "business_result", true},
		{"R12", "Что означает длительность финансирования в банковском предложении и в чём измеряется ставка?", "offer_credit_terms", false},
		{"C01", "Что означает встречное предложение? Для чего ИП предоставлять действующий патент?", "patent_right", true},
		{"C02", "Что такое невозобновляемая кредитная линия и кем подписывается договор после согласия с предложением?", "offer_line_limit,app_contract_signing", false},
		{"line and signer", "Как устроена невозобновляемая линия? Кто имеет право подписать кредитный договор?", "offer_line_limit,app_contract_signing", false},
		{"A4", "Объясните, что такое кредитная линия. После погашения транша по невозобновляемой линии снова можно получить эти деньги?", "offer_line_limit", false},
		{"A6", "Нужен прогноз погоды на завтра. И подскажите, что такое черновик заявки?", "app_draft_submission", true},
	} {
		for _, surface := range []string{"cabinet", "card"} {
			for _, role := range []string{"CLIENT", "ANALYST", "AGENT"} {
				if surface == "card" && role == "AGENT" {
					continue
				}
				t.Run(tc.id+"/"+surface+"/"+role, func(t *testing.T) {
					audience := pb.Audience_AUDIENCE_CLIENT
					if role == "ANALYST" {
						audience = pb.Audience_AUDIENCE_ANALYST
					}
					w := httptest.NewRecorder()
					if surface == "cabinet" {
						body, _ := json.Marshal(map[string]string{"question": tc.question})
						r := httptest.NewRequest(http.MethodPost, "/help", bytes.NewReader(body))
						ServeCabinet(w, r.WithContext(assistantauth.WithCheck(r.Context(), "test", allowTestRead)), target, role)
					} else {
						c := Context(v, audience, time.Now().UTC())
						body, _ := json.Marshal(SelectionRequest{
							ContextID: c.ContextId, SourceRevision: v.Revision,
							CatalogVersion: CatalogVersion, Mode: modeQuestion, Detail: "CONCISE", Question: tc.question,
						})
						ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/help", bytes.NewReader(body)), target, audience,
							allowTestRead, func(context.Context, HelpScope) (View, error) { return v, nil })
					}
					var sent []string
					for len(recorder.seen) > 0 {
						r := <-recorder.seen
						if len(r.Context.Statements) != 1 {
							t.Errorf("question %q sent %d facts", r.Question, len(r.Context.Statements))
							continue
						}
						id := strings.TrimPrefix(r.Context.Statements[0].Id, "s:advice:knowledge-")
						sent = append(sent, id)
						if tc.id == "R03" && !strings.Contains(r.Question, "неделя") {
							t.Errorf("dropped gap condition in %q", r.Question)
						}
						if tc.id == "A6" && strings.Contains(r.Question, "погод") {
							t.Errorf("sent an unrelated question to the model: %q", r.Question)
						}
						if tc.id == "C02" && strings.Contains(r.Question, "лини") == strings.Contains(r.Question, "договор") {
							t.Errorf("combined independent article questions: %q", r.Question)
						}
					}
					want := strings.Split(tc.sources, ",")
					if role == "AGENT" && !tc.agent {
						want = nil
					}
					if !slices.Equal(slices.Compact(sent), want) || (w.Code != 200 && w.Code != 503) {
						t.Fatalf("HTTP %d, candidates %v, want %v", w.Code, sent, want)
					}
				})
			}
		}
	}
}

func TestArticleQuestionBoundaries(t *testing.T) {
	for _, tc := range []struct {
		question string
		clauses  []string
	}{
		{
			"Объясните, что такое кредитная линия. После погашения лимит восстановится?",
			[]string{"Объясните, что такое кредитная линия", "После погашения лимит восстановится"},
		},
		{
			"Какова сумма кредита по предложению и известна ли комиссия за досрочное погашение?",
			[]string{"Какова сумма кредита по предложению", "известна ли комиссия за досрочное погашение"},
		},
		{
			"Когда просят прислать уточнения, где посмотреть, что дослать?",
			[]string{"Когда просят прислать уточнения, где посмотреть, что дослать"},
		},
		{
			"Подойдут ли выписки, если между ними пропущена неделя?",
			[]string{"Подойдут ли выписки, если между ними пропущена неделя"},
		},
	} {
		if got := cabinetClauses(tc.question); !slices.Equal(got, tc.clauses) {
			t.Errorf("%q: got %v, want %v", tc.question, got, tc.clauses)
		}
	}
}
