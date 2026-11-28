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
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

type recordedAdvisorRPC struct {
	pb.UnimplementedAssistantHelpServiceServer
	seen    chan *pb.HelpRequest
	failure codes.Code
	text    string
}

func (s *recordedAdvisorRPC) Help(_ context.Context, r *pb.HelpRequest) (*pb.HelpResponse, error) {
	s.seen <- r
	if s.failure != codes.OK {
		return nil, status.Error(s.failure, "test provider")
	}
	reply, err := renderPlan(r, advisorCompositionPlan(r), pb.ResponseSource_RESPONSE_SOURCE_MODEL, compositionPolicy.ModelVersion, pb.FallbackReason_FALLBACK_REASON_NONE, time.Now().UTC(), false)
	if err != nil {
		return nil, err
	}
	reply.PromptVersion = advisorFactsVersion
	reply.Blocks[0].Items[0].Text = s.text
	return reply, nil
}

func TestServeHTTPComposesOnlyAnsweredAdvisorFacts(t *testing.T) {
	const question = "Какую сумму банк предложил и какие документы нужны?"
	const offer = "Сумма действующего предложения банка — 3 000 000,00 руб."
	v := View{
		ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "4", Status: statusOfferAvailable,
		SnapshotKey: "advisor-composition", Offer: &pb.OfferContext{Id: "offer-1", AmountKopecks: 300000000, FinancingMode: financingSingle, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour))}, RequirementsPlan: advisorCashFlow(),
		Reason: "unrelated response note", Interface: CommandContext("APPLICATION_DETAILS", nil, []string{"EDIT_DRAFT"}, false),
	}
	for _, tc := range []struct {
		name, question, summary string
		failure                 codes.Code
		model, call             bool
	}{
		{"complete", question, offer, codes.OK, true, true},
		{"financial only", "Какой срок кредита и какая ставка по предложению?", "", codes.OK, false, false},
		{"plausible paraphrase of fixed amount", question, "Банк предложил 3 000 000,00 руб.", codes.OK, false, true},
		{"unsupported figure", question, "Банк предложил 9 рублей.", codes.OK, false, true},
		{"provider unavailable", question, "", codes.Unavailable, false, true},
		{"budget exhausted", question, "", codes.DeadlineExceeded, false, true},
		{"queue full", question, "", codes.ResourceExhausted, false, true},
		{"missing period", "За какой период?", "", codes.OK, false, false},
		{"statement status", "Выписка дошла до банка? Её уже проверили или пока только получили?", "", codes.OK, false, false},
		{"unsupported", "Какая погода завтра?", "", codes.OK, false, false},
		{"mixed partial", "Какую сумму банк предложил и какая погода?", "", codes.OK, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener, target := listenAssistantTest(t)
			server := grpc.NewServer()
			fake := &recordedAdvisorRPC{seen: make(chan *pb.HelpRequest, 2), failure: tc.failure, text: tc.summary}
			pb.RegisterAssistantHelpServiceServer(server, fake)
			go func() { _ = server.Serve(listener) }()
			t.Cleanup(server.Stop)
			c := Context(v, pb.Audience_AUDIENCE_CLIENT, time.Now().UTC())
			body, err := json.Marshal(SelectionRequest{ContextID: c.ContextId, SourceRevision: v.Revision, CatalogVersion: CatalogVersion, Mode: modeQuestion, Detail: "CONCISE", Question: tc.question})
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/help", bytes.NewReader(body)), target, pb.Audience_AUDIENCE_CLIENT, allowTestRead, func(context.Context, HelpScope) (View, error) { return v, nil })
			resp := new(pb.HelpResponse)
			if w.Code != 200 || protojson.Unmarshal(w.Body.Bytes(), resp) != nil || (resp.Source == pb.ResponseSource_RESPONSE_SOURCE_MODEL) != tc.model || (len(fake.seen) == 1) != tc.call {
				t.Fatalf("calls=%d HTTP %d %s", len(fake.seen), w.Code, w.Body)
			}
			if !tc.call {
				return
			}
			wire := <-fake.seen
			got := []string{}
			for _, s := range wire.Context.Statements {
				got = append(got, s.Id)
			}
			if !isAdvisorComposition(wire) || !slices.Equal(got, []string{"s:advice:offer-amount", "s:advice:missing-documents"}) || wire.Context.CurrentOffer != nil || len(wire.Context.Documents) > 0 || strings.Contains(wire.String(), v.Reason) {
				t.Fatalf("non-minimal request %s", wire)
			}
			if resp.Status != pb.AnswerStatus_ANSWER_STATUS_ANSWERED || len(resp.Evidence) != 2 || len(resp.Actions) != 1 || resp.Actions[0].TargetId != "requirement:cash-flow-1" || !strings.Contains(w.Body.String(), offer) || !strings.Contains(w.Body.String(), "Банковская выписка") || strings.Contains(w.Body.String(), "9 рублей") {
				t.Fatalf("incomplete response %s", resp)
			}
			if tc.model && (resp.Blocks[0].Items[0].StatementId != "s:advice:offer-amount" || len(resp.Blocks[0].Items[0].EvidenceIds) == 0 || resp.PromptVersion != advisorFactsVersion) {
				t.Fatalf("unattributed composition %s", resp)
			}
		})
	}
}

func TestAdvisorFactsKeepLoanTermAndSource(t *testing.T) {
	v := View{
		ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "1", Status: statusOfferAvailable,
		Offer: &pb.OfferContext{Id: "offer-test", TermMonths: 18, FinancingMode: financingSingle, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour))},
	}
	now := time.Now().UTC()
	req := &pb.HelpRequest{RequestId: "11111111-1111-4111-8111-111111111111", Context: Context(v, pb.Audience_AUDIENCE_CLIENT, now), Mode: pb.HelpMode_HELP_MODE_QUESTION, Detail: pb.Detail_DETAIL_CONCISE, Locale: "ru-RU", Question: "Какой срок у предложения банка?"}
	canonical, err := advisorAnswer(req, v, []adviceTopic{offerTermAdvice}, now)
	if err != nil {
		t.Fatal(err)
	}
	req.Context.InterfaceContext = nil
	req.Context.Statements[0].Required = true
	for _, tc := range []struct {
		text   string
		accept bool
	}{
		{canonical.Blocks[0].Items[0].Text, true},
		{"Можно взять кредит на 18 месяцев.", false},
		{"Срок действия предложения — 18 месяцев.", false},
		{"Срок предложения банка составляет 18 месяцев.", false},
		{"Срок кредита — 18 лет.", false},
		{"В нашей базе знаний указан кредит на 18 месяцев.", false},
		{"Банк предложил кредит.", false},
	} {
		got := proto.Clone(canonical).(*pb.HelpResponse)
		got.Source, got.PromptVersion = pb.ResponseSource_RESPONSE_SOURCE_MODEL, advisorFactsVersion
		got.Blocks[0].Items[0].Text = tc.text
		_, err := applyAdvisorFacts(req, canonical, got)
		if (err == nil) != tc.accept {
			t.Errorf("accepted=%t for %q: %v", err == nil, tc.text, err)
		}
	}
}

func TestAdvisorAnswersReceiptPeriodAndUnknownDecisionDate(t *testing.T) {
	v := View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "3", Status: "UNDER_REVIEW", RequirementsPlan: advisorCashFlow(), Documents: []*pb.DocumentContext{{Id: "statement-1", DocumentType: "BANK_STATEMENT"}}}
	w, out := postAdvice(t, v, pb.Audience_AUDIENCE_CLIENT, "/help", modeQuestion, "Выписку получили, за какой период она нужна и когда будет решение?", nil, nil)
	if w.Code != 200 || len(out.GetBlocks()) != 1 || len(out.Blocks[0].Items) != 3 {
		t.Fatalf("incomplete response %d %s", w.Code, w.Body)
	}
	for _, fact := range []string{"есть во вложениях", v.RequirementsPlan.Items[0].Period.From, v.RequirementsPlan.Items[0].Period.To, "дата решения банка не указана"} {
		if !strings.Contains(w.Body.String(), fact) {
			t.Errorf("missing %q", fact)
		}
	}
}

func TestArticleParaphraseKeepsDatesAndAuthority(t *testing.T) {
	for _, tc := range []struct {
		topic, text string
		ok          bool
	}{
		{"patent_right", "Банк проверяет, действителен ли патент на дату из требования.", true},
		{"patent_right", "Банк проверяет патент на дату подачи заявления.", false},
		{"patent_right", "Патент должен быть действителен в день выдачи требования.", false},
		{"app_draft_submission", "Сотрудник может отправить заявку на рассмотрение, когда документы готовы.", false},
		{"app_draft_submission", "Сотрудник с правом подачи может отправить заявку в банк.", true},
	} {
		if preservesArticleMeaning("s:advice:knowledge-"+tc.topic, tc.text) != tc.ok {
			t.Errorf("incorrect verification for %q", tc.text)
		}
	}
}

func TestAdvisorRewordingKeepsFeeReviewAndDeadlineMeaning(t *testing.T) {
	for _, tc := range []struct {
		field, source, answer string
		accept                bool
	}{
		{"early-repayment-fee", "Комиссия не указана.", "Размер комиссии за досрочный возврат неизвестен.", false},
		{"early-repayment-fee", "Комиссия не указана.", "Комиссия за досрочный возврат не взимается.", false},
		{"early-repayment-fee", "Комиссия не указана.", "Комиссия не указана, поэтому платить можно без комиссии.", false},
		{"statement-review", "Подтверждения проверки нет.", "Пока нет сведений о проверке выписки банком.", false},
		{"statement-review", "Подтверждения проверки нет.", "Выписка уже проверена.", false},
		{"offer-expiry", "Предложение действует до 12.08.2028 18:31 UTC.", "Вы можете принять предложение до 12.08.2028 18:31 UTC.", false},
		{"offer-expiry", "Предложение действует до 12.08.2028 18:31 UTC.", "Кредит нужно вернуть до 12.08.2028 18:31 UTC.", false},
		{"offer-expiry", "Предложение действует до 12.08.2028 18:31 UTC.", "Предложение действует до 12.08.2028 18:31 по Москве.", false},
	} {
		t.Run(tc.answer, func(t *testing.T) {
			if got := preservesCaseField("s:advice:"+tc.field, tc.answer, tc.source); got != tc.accept {
				t.Errorf("accepted=%t, want %t", got, tc.accept)
			}
		})
	}
}

func TestFixedOfferFieldsUseOnlyConfirmedOffer(t *testing.T) {
	now := time.Now().UTC()
	expires := now.Add(23 * time.Hour)
	for _, role := range []pb.Audience{pb.Audience_AUDIENCE_CLIENT, pb.Audience_AUDIENCE_ANALYST} {
		for _, offered := range []bool{false, true} {
			v := View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "5", Status: statusOfferAvailable}
			want := []string{
				"Сумма действующего предложения банка по этой заявке не подтверждена.", "Ставка по действующему предложению банка не подтверждена.",
				"Срок кредита по действующему предложению банка не подтверждён.", "Дата, до которой можно принять предложение банка, не подтверждена.", "В текущей заявке комиссия за досрочное погашение не указана.",
			}
			if offered {
				v.Offer = &pb.OfferContext{Id: "test-offer", AmountKopecks: 347890055, RateBps: 0, TermMonths: 19, ExpiresAt: timestamppb.New(expires), FinancingMode: financingSingle}
				want = []string{
					"Сумма действующего предложения банка — 3 478 900,55 руб.", "Ставка по предложению банка — 0,00% годовых.", "Срок кредита по предложению банка — 19 мес.",
					"Предложение банка действует до " + expires.Format("02.01.2006 15:04 UTC") + ".", "В доступных условиях предложения комиссия за досрочное погашение не указана. Уточните её в договоре или у банка.",
				}
			}
			req := &pb.HelpRequest{RequestId: "11111111-1111-4111-8111-111111111111", Context: Context(v, role, now), Mode: pb.HelpMode_HELP_MODE_QUESTION, Detail: pb.Detail_DETAIL_CONCISE, Locale: "ru-RU", Question: "Какие условия у моего предложения?"}
			reply, err := caseAdvice(context.Background(), "unused", req, v, []adviceTopic{offerAmountAdvice, offerRateAdvice, offerTermAdvice, offerExpiryAdvice, earlyRepaymentFeeAdvice})
			if err != nil {
				t.Fatal(err)
			}
			var texts []string
			for _, block := range reply.Blocks {
				for _, item := range block.Items {
					texts = append(texts, item.Text)
				}
			}
			if !slices.Equal(texts, want) || reply.Source != pb.ResponseSource_RESPONSE_SOURCE_TEMPLATE || reply.Status != pb.AnswerStatus_ANSWER_STATUS_PARTIAL || reply.FallbackReason != pb.FallbackReason_FALLBACK_REASON_NONE {
				t.Errorf("role %s, offer %t: got %v (%s, %s)", role, offered, texts, reply.Status, reply.FallbackReason)
			}
		}
	}
}
