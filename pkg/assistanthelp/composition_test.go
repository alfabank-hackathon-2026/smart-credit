package assistanthelp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

func TestCoveredCompositionKeepsEvidenceAndUncoveredFacts(t *testing.T) {
	facts := []*pb.Statement{}
	canonical := &pb.Block{Kind: pb.BlockKind_BLOCK_KIND_DETAILS}
	protected := map[string]bool{}
	add := func(id, target, text string) {
		facts = append(facts, &pb.Statement{Id: id, TargetId: target, EvidenceIds: []string{id}, Variants: []*pb.StatementVariant{{Id: variantConcise, Text: text}}})
		canonical.Items = append(canonical.Items, &pb.BlockItem{StatementId: id, Text: text, EvidenceIds: []string{id}})
		protected[id] = true
	}
	add("draft", "profile", "Заявка сохранена как черновик. Для продолжения откройте анкету.")
	add("requirement", "document", "Нужна выписка за октябрь.")
	add("warning", "document", "Документ загружен, но ещё не проверен.")
	add("first", "one", "Условия первого предложения. Платёж — 500 ₽.")
	add("second", "two", "Условия второго предложения. Платёж — 500 ₽.")
	text := "Откройте анкету, чтобы продолжить. За октябрь нужна выписка. Документ загружен, но пока не проверен."
	if !sourceBound(text, facts, nil, nil) {
		t.Fatal("grounded grammatical variations rejected")
	}
	out := composedBlocks(text, []*pb.Block{canonical}, facts, protected)
	got := []string{}
	for _, block := range out {
		for _, item := range block.Items {
			got = append(got, item.Text)
		}
	}
	want := []string{text, "Заявка сохранена как черновик.", canonical.Items[3].Text, canonical.Items[4].Text}
	if !slices.Equal(want, got) || !slices.Equal(out[0].Items[0].EvidenceIds, []string{"draft", "requirement", "warning"}) {
		t.Fatalf("coverage mismatch: %v", out)
	}
	for _, changed := range []string{"За ноябрь нужна выписка.", "За октябрь не нужна выписка.", "За октябрь нужна справка.", "Платёж — 500 ₽."} {
		if sourceBound(changed, facts, nil, nil) {
			t.Errorf("unproved statement accepted: %s", changed)
		}
	}
}

func TestCompositionBindsCoordinatedClaimsRublesAndDates(t *testing.T) {
	fact := func(id, text string) *pb.Statement {
		return &pb.Statement{Id: id, TargetId: "subject", Variants: []*pb.StatementVariant{{Id: variantConcise, Text: text}}}
	}
	facts := []*pb.Statement{
		fact("doc", "Нужна выписка за октябрь."), fact("warning", "Документ загружен, но ещё не проверен."),
		fact("offer", "Сумма предложения — 3 000 000,01 руб. на 2026-11-28."), fact("payment", "Платёж — 100,00 руб."),
	}
	for text, proven := range map[string]bool{
		"За октябрь требуется выписка, а документ загружен, но ещё не проверен.": true,
		"За октябрь требуется выписка, а документ загружен и проверен.":          false,
		"Сумма предложения — 3000000.01 ₽ на 28.11.2026.":                        true,
		"Платёж — 100 рублей.":                            true,
		"Платёж — 3000000.01 ₽.":                          false,
		"Сумма предложения — 3000000.10 ₽ на 28.11.2026.": false,
		"Сумма предложения — 3000000.01 ₽ на 29.11.2026.": false,
	} {
		if got := sourceBound(text, facts, nil, nil); got != proven {
			t.Errorf("proof=%v for %q, want %v", got, text, proven)
		}
	}
}

func TestCompositionIsPreservedOnlyAfterGatewayValidation(t *testing.T) {
	now := time.Now().UTC()
	c := Context(View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "1", Status: "DRAFT"}, pb.Audience_AUDIENCE_CLIENT, now)
	r := &pb.HelpRequest{RequestId: "11111111-1111-4111-8111-111111111111", Context: c, Mode: pb.HelpMode_HELP_MODE_NEXT_STEP, Detail: pb.Detail_DETAIL_CONCISE, Locale: "ru-RU"}
	canonical, err := Render(r, FallbackPlan(r), pb.ResponseSource_RESPONSE_SOURCE_MODEL, "qwen2.5:7b", pb.FallbackReason_FALLBACK_REASON_NONE, now)
	if err != nil {
		t.Fatal(err)
	}
	// A remote plan may put warning selections into DETAILS; preserve them by topic.
	for _, block := range canonical.Blocks {
		block.Kind = pb.BlockKind_BLOCK_KIND_DETAILS
	}
	reply := proto.Clone(canonical).(*pb.HelpResponse)
	reply.PromptVersion = "help-compose-v3"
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
	if out.PromptVersion != "help-compose-v3" {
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
	plan := s.plan
	if plan == nil {
		plan = FallbackPlan(r)
	}
	canonical, err := renderPlan(r, plan, pb.ResponseSource_RESPONSE_SOURCE_MODEL, compositionPolicy.ModelVersion, pb.FallbackReason_FALLBACK_REASON_NONE, time.Now().UTC(), false)
	if err != nil {
		return nil, err
	}
	received := proto.Clone(canonical).(*pb.HelpResponse)
	received.PromptVersion = compositionPolicy.Version
	received.Blocks = []*pb.Block{{Kind: pb.BlockKind_BLOCK_KIND_SUMMARY, Items: []*pb.BlockItem{{Text: s.text}}}}
	if checked, err := applyComposition(r, canonical, received); err == nil {
		return checked, nil
	}
	return received, nil
}

func TestCallValidatesCompositionOverGRPC(t *testing.T) {
	for _, text := range []string{"Проверьте сведения в заявке.", "Откройте Т-Банк.", "Уточните валюту."} {
		t.Run(text, func(t *testing.T) {
			listener, target := listenAssistantTest(t)
			server := grpc.NewServer()
			pb.RegisterAssistantHelpServiceServer(server, &compositionRPC{text: text})
			go func() { _ = server.Serve(listener) }()
			t.Cleanup(server.Stop)
			now := time.Now().UTC()
			c := Context(View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "1", Status: "DRAFT"}, pb.Audience_AUDIENCE_CLIENT, now)
			request := &pb.HelpRequest{RequestId: "11111111-1111-4111-8111-111111111111", Context: c, Mode: pb.HelpMode_HELP_MODE_NEXT_STEP, Detail: pb.Detail_DETAIL_CONCISE, Locale: "ru-RU"}
			if text == "Уточните валюту." {
				request.Mode = pb.HelpMode_HELP_MODE_QUESTION
				request.Question = "Каких данных не хватает?"
				request.TargetIds = []string{"application"}
				for _, statement := range c.Statements {
					statement.Topic = pb.StatementTopic_STATEMENT_TOPIC_DATA_QUALITY
					for _, variant := range statement.Variants {
						variant.Text = "Валюта суммы не подтверждена. Уточните валюту."
					}
				}
			}
			reply, err := Call(context.Background(), target, request)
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
	canonical, err := Render(r, FallbackPlan(r), pb.ResponseSource_RESPONSE_SOURCE_MODEL, "qwen2.5:7b", pb.FallbackReason_FALLBACK_REASON_NONE, now)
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
	v := View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "1", Status: "DRAFT", Interface: &pb.InterfaceContext{ScreenId: "APPLICATION_DETAILS", Commands: []*pb.CommandAvailability{{Id: "SIGN", Label: "Подписать", Enabled: false}, {Id: "SUBMIT", Label: "Отправить заявку", Enabled: true}}}}
	c := Context(v, pb.Audience_AUDIENCE_CLIENT, now)
	r := &pb.HelpRequest{RequestId: "11111111-1111-4111-8111-111111111111", Context: c, Mode: pb.HelpMode_HELP_MODE_NEXT_STEP, Detail: pb.Detail_DETAIL_CONCISE, Locale: "ru-RU"}
	canonical, err := Render(r, FallbackPlan(r), pb.ResponseSource_RESPONSE_SOURCE_MODEL, "qwen2.5:7b", pb.FallbackReason_FALLBACK_REASON_NONE, now)
	if err != nil {
		t.Fatal(err)
	}
	received := proto.Clone(canonical).(*pb.HelpResponse)
	received.PromptVersion = compositionPolicy.Version
	for _, test := range []struct {
		text    string
		allowed bool
	}{{"Нажмите «Отправка заявки».", true}, {"Нажмите кнопку Отправка заявки.", true}, {"Нажмите на кнопку «Отправка заявки».", true}, {"Нажмите на кнопку «Подписать».", false}, {"Нажмите «Подписать».", false}, {"Нажмите «Несуществующая кнопка».", false}, {"Подпишите документы.", false}} {
		received.Blocks = []*pb.Block{{Kind: pb.BlockKind_BLOCK_KIND_SUMMARY, Items: []*pb.BlockItem{{Text: test.text}}}}
		_, err := applyComposition(r, canonical, received)
		if (err == nil) != test.allowed {
			t.Errorf("%q allowed=%v, error=%v", test.text, test.allowed, err)
		}
	}
}

func TestModelClarificationRequiresCatalogTemplate(t *testing.T) {
	now := time.Now().UTC()
	c := Context(View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "1", Status: "DRAFT", Preferences: &assessment.Preferences{}}, pb.Audience_AUDIENCE_CLIENT, now)
	r := &pb.HelpRequest{RequestId: "11111111-1111-4111-8111-111111111111", Context: c, Mode: pb.HelpMode_HELP_MODE_QUESTION, Question: "Хватит ли на закупку?", Detail: pb.Detail_DETAIL_CONCISE, Locale: "ru-RU"}
	plan := &pb.AnswerPlan{Status: pb.AnswerStatus_ANSWER_STATUS_CLARIFY, ClarifyTargetIds: []string{"purchase-need"}}
	canonical, err := Render(r, plan, pb.ResponseSource_RESPONSE_SOURCE_MODEL, "qwen2.5:7b", pb.FallbackReason_FALLBACK_REASON_NONE, now)
	if err != nil {
		t.Fatal(err)
	}
	received := proto.Clone(canonical).(*pb.HelpResponse)
	received.PromptVersion = compositionPolicy.Version
	received.Blocks = []*pb.Block{{Kind: pb.BlockKind_BLOCK_KIND_SUMMARY, Items: []*pb.BlockItem{{Text: "Уточните собственные средства."}}}}
	if _, err := applyComposition(r, canonical, received); err == nil {
		t.Fatal("accepted model-authored clarification")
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
	if _, err := Render(r, plan, pb.ResponseSource_RESPONSE_SOURCE_MODEL, "qwen2.5:7b", pb.FallbackReason_FALLBACK_REASON_NONE, now); err != nil {
		t.Fatal(err)
	}
	plan.ActionIds = []string{"invented-action"}
	if _, err := Render(r, plan, pb.ResponseSource_RESPONSE_SOURCE_MODEL, "qwen2.5:7b", pb.FallbackReason_FALLBACK_REASON_NONE, now); err == nil {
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
			r = projectHelpRequest(r)
			plan := &pb.AnswerPlan{Status: pb.AnswerStatus_ANSWER_STATUS_ANSWERED}
			block := &pb.PlanBlock{Kind: pb.BlockKind_BLOCK_KIND_DETAILS}
			for _, s := range r.Context.Statements {
				block.Selections = append(block.Selections, &pb.Selection{StatementId: s.Id, VariantId: variantConcise})
			}
			plan.Blocks = []*pb.PlanBlock{block}
			legacy, err := Render(r, plan, pb.ResponseSource_RESPONSE_SOURCE_MODEL, "qwen2.5:7b", pb.FallbackReason_FALLBACK_REASON_NONE, now)
			if err != nil || legacy.Source != pb.ResponseSource_RESPONSE_SOURCE_TEMPLATE {
				t.Fatalf("test must exceed canonical limit: %v", err)
			}
			listener, target := listenAssistantTest(t)
			server := grpc.NewServer()
			pb.RegisterAssistantHelpServiceServer(server, &compositionRPC{text: "Проверьте сведения в заявке перед продолжением.", plan: plan})
			go func() { _ = server.Serve(listener) }()
			t.Cleanup(server.Stop)
			got, err := Call(context.Background(), target, r)
			if required {
				if !errors.Is(err, ErrModelRejected) {
					t.Fatalf("required facts must not be lost: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Source != pb.ResponseSource_RESPONSE_SOURCE_MODEL || got.PromptVersion != "help-compose-v3" {
				t.Fatalf("short generated answer discarded: %v", got.Source)
			}
		})
	}
}

func TestV2EnvelopeValidatesAllReturnedFields(t *testing.T) {
	now := time.Now().UTC()
	c := Context(View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "1", Status: "DRAFT"}, pb.Audience_AUDIENCE_CLIENT, now)
	r := projectHelpRequest(&pb.HelpRequest{RequestId: "11111111-1111-4111-8111-111111111111", Context: c, Mode: pb.HelpMode_HELP_MODE_NEXT_STEP, Detail: pb.Detail_DETAIL_CONCISE, Locale: "ru-RU"})
	original, err := Render(r, FallbackPlan(r), pb.ResponseSource_RESPONSE_SOURCE_MODEL, compositionPolicy.ModelVersion, pb.FallbackReason_FALLBACK_REASON_NONE, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = validatedRemoteResponse(r, original, now); err != nil {
		t.Fatalf("valid reply: %v", err)
	}
	for name, change := range map[string]func(*pb.HelpResponse){
		"unknown policy":     func(p *pb.HelpResponse) { p.PromptVersion = "help-compose-v1" },
		"unrecognized model": func(p *pb.HelpResponse) { p.ModelVersion = "unverified" },
		"extra origin":       func(p *pb.HelpResponse) { p.Evidence = append(p.Evidence, &pb.Evidence{Id: "unrelated"}) },
		"extra action":       func(p *pb.HelpResponse) { p.Actions = append(p.Actions, &pb.Action{Id: "unrelated"}) },
		"changed fact":       func(p *pb.HelpResponse) { p.Blocks[0].Items[0].Text = "Сведения изменились." },
		"context mismatch":   func(p *pb.HelpResponse) { p.ContextId = "older" },
		"timestamp absent":   func(p *pb.HelpResponse) { p.GeneratedAt = nil },
	} {
		t.Run(name, func(t *testing.T) {
			p := proto.Clone(original).(*pb.HelpResponse)
			change(p)
			if _, err := validatedRemoteResponse(r, p, now); !errors.Is(err, ErrModelRejected) {
				t.Fatalf("unexpected validation result: %v", err)
			}
		})
	}
}

func TestProjectionKeepsIndependentSubjectsAndTheirEvidence(t *testing.T) {
	now := time.Now().UTC()
	c := Context(View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "1", Status: "DRAFT"}, pb.Audience_AUDIENCE_CLIENT, now)
	for _, fact := range []struct {
		id    string
		topic pb.StatementTopic
	}{
		{"document", pb.StatementTopic_STATEMENT_TOPIC_REQUIREMENT},
		{"amount", pb.StatementTopic_STATEMENT_TOPIC_AFFORDABILITY},
		{"unrelated", pb.StatementTopic_STATEMENT_TOPIC_CHANGE},
	} {
		c.Statements = append(c.Statements, &pb.Statement{Id: fact.id, Topic: fact.topic, TargetId: "application", EvidenceIds: []string{"e:application"}})
	}
	c.CurrentOffer = &pb.OfferContext{Id: "offer-identity"}
	request := &pb.HelpRequest{Context: c, Mode: pb.HelpMode_HELP_MODE_QUESTION, Question: "Когда нужен документ и какова ставка?"}
	projected := projectHelpRequest(request)
	selected := map[string]bool{}
	for _, s := range projected.Context.Statements {
		selected[s.Id] = true
	}
	if !selected["document"] || !selected["amount"] || selected["unrelated"] {
		t.Fatalf("wrong scope: %v", selected)
	}
	if projected.Context.CurrentOffer != nil || request.Context.CurrentOffer == nil {
		t.Fatal("offer projection changed original context")
	}
}

func TestFactorProjectionBindsTheTargetAndEvidence(t *testing.T) {
	r := &pb.HelpRequest{Mode: pb.HelpMode_HELP_MODE_QUESTION, Question: "Какие факторы учитываются при оценке риска? Какие показатели влияют на оценку?", Context: &pb.HelpContext{
		Targets:  []*pb.Target{{Id: "flow", Kind: pb.TargetKind_TARGET_KIND_FACTOR}, {Id: "option", Kind: pb.TargetKind_TARGET_KIND_OPTION}},
		Evidence: []*pb.Evidence{{Id: "periods", Kind: pb.EvidenceKind_EVIDENCE_KIND_FINANCIAL}, {Id: "form", Kind: pb.EvidenceKind_EVIDENCE_KIND_DOCUMENT}},
		Actions:  []*pb.Action{{Id: "open-flow", TargetId: "flow"}, {Id: "open-option", TargetId: "option"}},
	}}
	for _, fact := range []struct{ id, target, source string }{{"flow", "flow", "periods"}, {"other-source", "flow", "form"}, {"other-target", "option", "periods"}} {
		r.Context.Statements = append(r.Context.Statements, &pb.Statement{Id: fact.id, Topic: pb.StatementTopic_STATEMENT_TOPIC_AFFORDABILITY, TargetId: fact.target, EvidenceIds: []string{fact.source}})
	}
	projected := projectHelpRequest(r)
	if got := projected.Context; len(got.Statements) != 1 || got.Statements[0].Id != "flow" || len(got.Evidence) != 1 || got.Evidence[0].Id != "periods" || len(got.Actions) != 1 || got.Actions[0].TargetId != "flow" {
		t.Fatalf("unexpected factor projection %v", got)
	}
	if got := questionTopics(r.Question); len(got) != 3 {
		t.Fatalf("repeated overview topics %v", got)
	}
}

func TestSelectorMustPreserveCanonicalOrderAndAction(t *testing.T) {
	r := &pb.HelpRequest{Mode: pb.HelpMode_HELP_MODE_QUESTION, Detail: pb.Detail_DETAIL_CONCISE, Question: "Какая сумма финансирования нужна?", Context: &pb.HelpContext{
		Audience: pb.Audience_AUDIENCE_ANALYST, Actions: []*pb.Action{{Id: "view", TargetId: "subject"}},
	}}
	for i, id := range []string{"need", "funds", "offer"} {
		r.Context.Statements = append(r.Context.Statements, &pb.Statement{Id: id, Topic: pb.StatementTopic_STATEMENT_TOPIC_AFFORDABILITY, TargetId: "subject", Required: true, Priority: []uint32{100, 99, 98}[i]})
	}
	base := FallbackPlan(r)
	refs := base.Blocks[0].Selections
	base.Blocks[0].Selections = []*pb.Selection{{StatementId: refs[1].StatementId, VariantId: variantConcise}, refs[0], refs[2]}
	if !matchesSelectorPlan(r, base) {
		t.Fatalf("verified choice rejected: %v", base)
	}
	invalidOrder := proto.Clone(base).(*pb.AnswerPlan)
	refs = invalidOrder.Blocks[0].Selections
	refs[1], refs[2] = refs[2], refs[1]
	if matchesSelectorPlan(r, invalidOrder) {
		t.Fatal("unreconstructible order accepted")
	}
	base.ActionIds = nil
	if matchesSelectorPlan(r, base) {
		t.Fatal("lost applicable action")
	}
}

func TestTechnicalTemplateMatchesLocalRebuild(t *testing.T) {
	now := time.Now().UTC()
	c := Context(View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "1", Status: "DRAFT"}, pb.Audience_AUDIENCE_CLIENT, now)
	r := projectHelpRequest(&pb.HelpRequest{RequestId: "11111111-1111-4111-8111-111111111111", Context: c, Mode: pb.HelpMode_HELP_MODE_NEXT_STEP, Detail: pb.Detail_DETAIL_CONCISE, Locale: "ru-RU"})
	canonical, err := Fallback(r, pb.FallbackReason_FALLBACK_REASON_INVALID_MODEL_OUTPUT, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := validatedRemoteResponse(r, canonical, now); err != nil {
		t.Fatal(err)
	}
	alternate := proto.Clone(canonical.Plan).(*pb.AnswerPlan)
	alternate.Blocks[0].Selections[0].VariantId = variantDetailed
	reply, err := Render(r, alternate, pb.ResponseSource_RESPONSE_SOURCE_TEMPLATE, "", canonical.FallbackReason, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := validatedRemoteResponse(r, reply, now); !errors.Is(err, ErrModelRejected) {
		t.Fatalf("unexpected alternate technical template %v", err)
	}
}

func TestSourceReviewKeepsConfirmedStepsOnTheSameSubject(t *testing.T) {
	r := &pb.HelpRequest{Mode: pb.HelpMode_HELP_MODE_QUESTION, Context: &pb.HelpContext{Audience: pb.Audience_AUDIENCE_ANALYST}}
	for _, f := range []struct {
		id, target string
		topic      pb.StatementTopic
	}{
		{"variance", "subject", pb.StatementTopic_STATEMENT_TOPIC_DATA_QUALITY},
		{"decision", "subject", pb.StatementTopic_STATEMENT_TOPIC_DECISION},
		{"check", "subject", pb.StatementTopic_STATEMENT_TOPIC_NEXT_STEP},
		{"other-check", "other", pb.StatementTopic_STATEMENT_TOPIC_NEXT_STEP},
		{"amount", "other", pb.StatementTopic_STATEMENT_TOPIC_AFFORDABILITY},
	} {
		r.Context.Statements = append(r.Context.Statements, &pb.Statement{Id: f.id, TargetId: f.target, Topic: f.topic, Required: true, EvidenceIds: []string{"evidence"}})
	}
	for _, q := range []string{"Сверьте значения в форме и банковской выписке. Какой шаг нужно предпринять дальше?", "Цифры расчёта расходятся с показателями в анкете.", "В форме один итог, а в выписке другой."} {
		r.Question = q
		p := projectHelpRequest(r)
		selected := map[string]bool{}
		for _, s := range p.Context.Statements {
			selected[s.Id] = true
		}
		if len(selected) != 3 || !selected["variance"] || !selected["decision"] || !selected["check"] {
			t.Fatalf("wrong source-review projection: %q %v", q, selected)
		}
		if !structuredTask(p) || len(selectorChoices(p, FallbackPlan(p))) != 3 {
			t.Fatal("review facts unavailable to selector")
		}
	}
}
