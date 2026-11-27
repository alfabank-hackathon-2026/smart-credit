package assistanthelp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

func TestCompositionIsPreservedOnlyAfterGatewayValidation(t *testing.T) {
	now := time.Now().UTC()
	c := Context(View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "1", Status: "DRAFT"}, pb.Audience_AUDIENCE_CLIENT, now)
	r := &pb.HelpRequest{RequestId: "11111111-1111-4111-8111-111111111111", Context: c, Mode: pb.HelpMode_HELP_MODE_NEXT_STEP, Detail: pb.Detail_DETAIL_CONCISE, Locale: "ru-RU"}
	canonical, err := Render(r, FallbackPlan(r), pb.ResponseSource_RESPONSE_SOURCE_MODEL, "qwen", pb.FallbackReason_FALLBACK_REASON_NONE, now)
	if err != nil {
		t.Fatal(err)
	}
	// A remote plan may put warning selections into DETAILS; preserve them by topic.
	for _, block := range canonical.Blocks {
		block.Kind = pb.BlockKind_BLOCK_KIND_DETAILS
	}
	reply := proto.Clone(canonical).(*pb.HelpResponse)
	reply.PromptVersion = "help-compose-v1"
	reply.Blocks = []*pb.Block{{Kind: pb.BlockKind_BLOCK_KIND_SUMMARY, Items: []*pb.BlockItem{{Text: "Проверьте сведения в заявке перед продолжением."}}}}
	out, err := applyComposition(r, canonical, reply)
	if err != nil {
		t.Fatal(err)
	}
	if out.Blocks[0].Items[0].Text != reply.Blocks[0].Items[0].Text {
		t.Fatal("model text was replaced")
	}
	if !strings.Contains(out.String(), "Демонстрационный расчёт") {
		t.Fatal("required caveat lost")
	}
	if out.PromptVersion != "help-compose-v1" {
		t.Fatal("version lost")
	}
	for _, text := range []string{"Откройте Т-Банк.", "Кредит одобрен.", "Ставка 2%.", "Нажмите Стандарты.", "Документ проверен.", "https://bank.test"} {
		reply.Blocks[0].Items[0].Text = text
		if _, err := applyComposition(r, canonical, reply); err == nil {
			t.Errorf("accepted %q", text)
		}
	}
	reply.Blocks[0].Items[0].Text = "Проверьте сведения в заявке."
	r.Context.Audience = pb.Audience_AUDIENCE_UNSPECIFIED
	if _, err := applyComposition(r, canonical, reply); err == nil {
		t.Fatal("accepted prose with unknown audience")
	}
}

func TestCompositionRejectsNegationChangeAndKeepsKnownNumbers(t *testing.T) {
	for _, pair := range [][2]string{
		{"Документ проверен.", "Документ ещё не проверен."},
		{"Кредит одобрен.", "Кредит не одобрен."},
		{"Документы не нужны.", "Документы нужны."},
		{"Сумма 500.", "Сумма 400."},
		{"Сумма — 24 руб., срок — 400000 мес., ставка — 18%.", "Вариант: 400000 руб. на 18 мес. под 24% годовых."},
		{"Выписка больше не требуется.", "Нужна выписка."},
		{"Проверка документа завершена.", "Документ ещё не проверен."},
		{"Кредит выдадут после проверки выписки.", "Нужна выписка."},
		{"Выписку рассмотрят за один день.", "Нужна выписка."},
		{"Выписка нужна для проверки расходов.", "Нужна выписка. Документ ещё не проверен."},
		{"Ваш банк ФинГуру.", "Нужна выписка."},
	} {
		if err := validateComposedText(pair[0], pair[1], 800); err == nil {
			t.Errorf("accepted %q against %q", pair[0], pair[1])
		}
	}
	if err := validateComposedText("Сумма предложения — 400.", "Сумма 400.", 800); err != nil {
		t.Fatal(err)
	}
}

// Exercise the actual caller: it used to silently discard every model-authored word.
type compositionRPC struct {
	pb.UnimplementedAssistantHelpServiceServer
	text string
	plan *pb.AnswerPlan
}

func (s *compositionRPC) Help(_ context.Context, r *pb.HelpRequest) (*pb.HelpResponse, error) {
	var response *pb.HelpResponse
	if s.plan != nil {
		response = &pb.HelpResponse{RequestId: r.RequestId, ContextId: r.Context.ContextId, SourceRevision: r.Context.SourceRevision, Status: s.plan.Status, Plan: s.plan, Source: pb.ResponseSource_RESPONSE_SOURCE_MODEL, FallbackReason: pb.FallbackReason_FALLBACK_REASON_NONE, ModelVersion: "qwen", CatalogVersion: CatalogVersion}
	} else {
		var err error
		response, err = Render(r, FallbackPlan(r), pb.ResponseSource_RESPONSE_SOURCE_MODEL, "qwen", pb.FallbackReason_FALLBACK_REASON_NONE, time.Now().UTC())
		if err != nil {
			return nil, err
		}
	}
	response.PromptVersion = "help-compose-v1"
	response.Blocks = []*pb.Block{{Kind: pb.BlockKind_BLOCK_KIND_SUMMARY, Items: []*pb.BlockItem{{Text: s.text}}}}
	// These untrusted response actions must never replace the source actions.
	response.Actions = []*pb.Action{{Id: "invented", Label: "Стандарты"}}
	return response, nil
}

func TestCallValidatesCompositionOverGRPC(t *testing.T) {
	for _, text := range []string{"Проверьте сведения в заявке.", "Откройте Т-Банк.", "Уточните валюту суммы."} {
		t.Run(text, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			server := grpc.NewServer()
			pb.RegisterAssistantHelpServiceServer(server, &compositionRPC{text: text})
			go func() { _ = server.Serve(listener) }()
			t.Cleanup(server.Stop)
			now := time.Now().UTC()
			c := Context(View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "1", Status: "DRAFT"}, pb.Audience_AUDIENCE_CLIENT, now)
			request := &pb.HelpRequest{RequestId: "11111111-1111-4111-8111-111111111111", Context: c, Mode: pb.HelpMode_HELP_MODE_NEXT_STEP, Detail: pb.Detail_DETAIL_CONCISE, Locale: "ru-RU"}
			if text == "Уточните валюту суммы." {
				request.Mode = pb.HelpMode_HELP_MODE_QUESTION
				request.Question = "Каких данных не хватает?"
				for _, statement := range c.Statements {
					statement.Topic = pb.StatementTopic_STATEMENT_TOPIC_DATA_QUALITY
					for _, variant := range statement.Variants {
						variant.Text = "Валюта суммы не подтверждена. Уточните валюту."
					}
				}
			}
			reply, err := Call(context.Background(), listener.Addr().String(), request)
			if text == "Откройте Т-Банк." {
				if !errors.Is(err, ErrModelRejected) {
					t.Fatalf("unsafe text must be an explicit rejection, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if reply.Blocks[0].Items[0].Text != text {
				t.Fatal("caller discarded generated prose")
			}
			for _, action := range reply.Actions {
				if action.Id == "invented" {
					t.Fatal("accepted fabricated button")
				}
			}
		})
	}
}

func TestCurrentOfferTermsSurviveComposition(t *testing.T) {
	now := time.Now().UTC()
	c := Context(View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "1", Status: "OFFER_AVAILABLE"}, pb.Audience_AUDIENCE_CLIENT, now)
	terms := "Актуальное предложение: 3000000 руб. на 12 мес., ставка 18%."
	c.Statements = append(c.Statements, &pb.Statement{Id: statementCurrentOffer, TargetId: "decision", Topic: pb.StatementTopic_STATEMENT_TOPIC_DECISION, EvidenceIds: []string{"e:decision"}, Variants: []*pb.StatementVariant{{Id: variantConcise, Text: terms}, {Id: variantDetailed, Text: terms}}})
	r := &pb.HelpRequest{RequestId: "11111111-1111-4111-8111-111111111111", Context: c, Mode: pb.HelpMode_HELP_MODE_DECISION, Detail: pb.Detail_DETAIL_CONCISE, Locale: "ru-RU"}
	canonical, err := Render(r, FallbackPlan(r), pb.ResponseSource_RESPONSE_SOURCE_MODEL, "qwen", pb.FallbackReason_FALLBACK_REASON_NONE, now)
	if err != nil {
		t.Fatal(err)
	}
	received := proto.Clone(canonical).(*pb.HelpResponse)
	received.PromptVersion = compositionPolicy.Version
	received.Blocks = []*pb.Block{{Kind: pb.BlockKind_BLOCK_KIND_SUMMARY, Items: []*pb.BlockItem{{Text: "Условия приведены ниже."}}}}
	reply, err := applyComposition(r, canonical, received)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, block := range reply.Blocks {
		for _, item := range block.Items {
			if item.Text == terms {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("current offer numeric terms lost from model-authored response")
	}
}

func TestCompositionAllowsOnlyActualEnabledButtons(t *testing.T) {
	now := time.Now().UTC()
	v := View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "1", Status: "DRAFT", Interface: &pb.InterfaceContext{ScreenId: "APPLICATION_DETAILS", Commands: []*pb.CommandAvailability{{Id: "SIGN", Label: "Подписать", Enabled: false}}}}
	c := Context(v, pb.Audience_AUDIENCE_CLIENT, now)
	r := &pb.HelpRequest{RequestId: "11111111-1111-4111-8111-111111111111", Context: c, Mode: pb.HelpMode_HELP_MODE_NEXT_STEP, Detail: pb.Detail_DETAIL_CONCISE, Locale: "ru-RU"}
	canonical, err := Render(r, FallbackPlan(r), pb.ResponseSource_RESPONSE_SOURCE_MODEL, "qwen", pb.FallbackReason_FALLBACK_REASON_NONE, now)
	if err != nil {
		t.Fatal(err)
	}
	received := proto.Clone(canonical).(*pb.HelpResponse)
	received.PromptVersion = compositionPolicy.Version
	for _, test := range []struct {
		text    string
		allowed bool
	}{{"Нажмите «Следующий шаг».", true}, {"Нажмите кнопку Следующий шаг.", true}, {"Нажмите на кнопку «Следующий шаг».", true}, {"Нажмите на кнопку «Подписать».", false}, {"Нажмите «Подписать».", false}, {"Нажмите «Несуществующая кнопка».", false}, {"Подпишите документы.", false}} {
		received.Blocks = []*pb.Block{{Kind: pb.BlockKind_BLOCK_KIND_SUMMARY, Items: []*pb.BlockItem{{Text: test.text}}}}
		_, err := applyComposition(r, canonical, received)
		if (err == nil) != test.allowed {
			t.Errorf("%q allowed=%v, error=%v", test.text, test.allowed, err)
		}
	}
}

func TestModelClarificationUsesRelevantServerContext(t *testing.T) {
	now := time.Now().UTC()
	c := Context(View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "1", Status: "DRAFT", Preferences: &assessment.Preferences{}}, pb.Audience_AUDIENCE_CLIENT, now)
	r := &pb.HelpRequest{RequestId: "11111111-1111-4111-8111-111111111111", Context: c, Mode: pb.HelpMode_HELP_MODE_QUESTION, Question: "Хватит ли на закупку?", Detail: pb.Detail_DETAIL_CONCISE, Locale: "ru-RU"}
	plan := &pb.AnswerPlan{Status: pb.AnswerStatus_ANSWER_STATUS_CLARIFY, ClarifyTargetIds: []string{"purchase-need"}}
	canonical, err := Render(r, plan, pb.ResponseSource_RESPONSE_SOURCE_MODEL, "qwen", pb.FallbackReason_FALLBACK_REASON_NONE, now)
	if err != nil {
		t.Fatal(err)
	}
	received := proto.Clone(canonical).(*pb.HelpResponse)
	received.PromptVersion = compositionPolicy.Version
	received.Blocks = []*pb.Block{{Kind: pb.BlockKind_BLOCK_KIND_SUMMARY, Items: []*pb.BlockItem{{Text: "Уточните собственные средства."}}}}
	if _, err := applyComposition(r, canonical, received); err != nil {
		t.Fatal(err)
	}
}

func TestSharedProductGroundingExamples(t *testing.T) {
	data, err := os.ReadFile("testdata/prose-validation.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		ID, Source, Text string
		Allowed          bool
	}
	if err = json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			err := validateComposedText(c.Text, c.Source, 1300)
			if (err == nil) != c.Allowed {
				t.Fatalf("allowed=%v, error=%v", c.Allowed, err)
			}
		})
	}
}

func TestInsufficientDataCanOpenVerifiedNavigation(t *testing.T) {
	now := time.Now().UTC()
	c := Context(View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "1", Status: "DRAFT", Preferences: &assessment.Preferences{}}, pb.Audience_AUDIENCE_CLIENT, now)
	r := &pb.HelpRequest{RequestId: "11111111-1111-4111-8111-111111111111", Context: c, Mode: pb.HelpMode_HELP_MODE_QUESTION, Question: "Сколько своих средств нужно подтвердить?", Detail: pb.Detail_DETAIL_CONCISE, Locale: "ru-RU"}
	plan := &pb.AnswerPlan{Status: pb.AnswerStatus_ANSWER_STATUS_INSUFFICIENT_DATA, Blocks: []*pb.PlanBlock{{Kind: pb.BlockKind_BLOCK_KIND_DETAILS, Selections: []*pb.Selection{{StatementId: "s:purchase-need", VariantId: variantConcise}}}}, ActionIds: []string{"open:purchase-need"}}
	if _, err := Render(r, plan, pb.ResponseSource_RESPONSE_SOURCE_MODEL, "qwen", pb.FallbackReason_FALLBACK_REASON_NONE, now); err != nil {
		t.Fatal(err)
	}
	plan.ActionIds = []string{"invented-action"}
	if _, err := Render(r, plan, pb.ResponseSource_RESPONSE_SOURCE_MODEL, "qwen", pb.FallbackReason_FALLBACK_REASON_NONE, now); err == nil {
		t.Fatal("unverified action accepted")
	}
}

func TestRichCompositionLimitsOnlyVisibleProtectedFacts(t *testing.T) {
	for _, required := range []bool{false, true} {
		t.Run(fmt.Sprint(required), func(t *testing.T) {
			now := time.Now().UTC()
			c := Context(View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "r1", Status: "DRAFT"}, pb.Audience_AUDIENCE_CLIENT, now)
			for i := 0; i < 7; i++ {
				text := strings.Repeat("Сведения в заявке перед продолжением. ", 9)
				c.Statements = append(c.Statements, &pb.Statement{Id: fmt.Sprintf("optional-%d", i), TargetId: "application", Required: required, Topic: pb.StatementTopic_STATEMENT_TOPIC_PROFILE, EvidenceIds: []string{"e:application"}, Variants: []*pb.StatementVariant{{Id: variantConcise, Text: text}, {Id: variantDetailed, Text: text}}})
			}
			r := &pb.HelpRequest{RequestId: "11111111-1111-4111-8111-111111111111", Context: c, Mode: pb.HelpMode_HELP_MODE_QUESTION, Question: "Что нужно проверить?", Detail: pb.Detail_DETAIL_CONCISE, Locale: "ru-RU"}
			plan := &pb.AnswerPlan{Status: pb.AnswerStatus_ANSWER_STATUS_ANSWERED}
			block := &pb.PlanBlock{Kind: pb.BlockKind_BLOCK_KIND_DETAILS}
			for _, s := range c.Statements {
				block.Selections = append(block.Selections, &pb.Selection{StatementId: s.Id, VariantId: variantConcise})
			}
			plan.Blocks = []*pb.PlanBlock{block}
			legacy, err := Render(r, plan, pb.ResponseSource_RESPONSE_SOURCE_MODEL, "qwen", pb.FallbackReason_FALLBACK_REASON_NONE, now)
			if err != nil || legacy.Source != pb.ResponseSource_RESPONSE_SOURCE_TEMPLATE {
				t.Fatalf("test must exceed canonical limit: %v", err)
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			server := grpc.NewServer()
			pb.RegisterAssistantHelpServiceServer(server, &compositionRPC{text: "Проверьте сведения в заявке перед продолжением.", plan: plan})
			go func() { _ = server.Serve(listener) }()
			t.Cleanup(server.Stop)
			got, err := Call(context.Background(), listener.Addr().String(), r)
			if required {
				if !errors.Is(err, ErrModelRejected) {
					t.Fatalf("required facts must not be lost: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Source != pb.ResponseSource_RESPONSE_SOURCE_MODEL || got.PromptVersion != "help-compose-v1" {
				t.Fatalf("short generated answer discarded: %v", got.Source)
			}
		})
	}
}
