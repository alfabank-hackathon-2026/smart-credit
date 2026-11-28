package assistanthelp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/requirements"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
)

func advisorCashFlow() *commonpb.RequirementsPlan {
	return &commonpb.RequirementsPlan{PolicyVersion: "sme-profile-v2", ReferenceDate: "2026-09-01", Items: []*commonpb.Requirement{{
		Id: "cash-flow-1", Code: "CASH_FLOW", Label: "Банковская выписка", Kind: commonpb.RequirementKind_REQUIREMENT_KIND_DOCUMENT,
		Status: commonpb.RequirementStatus_REQUIREMENT_STATUS_MISSING, RequiredAt: commonpb.RequirementStage_REQUIREMENT_STAGE_ASSESSMENT,
		AcceptedDocumentTypes: []commonpb.DocumentType{commonpb.DocumentType_DOCUMENT_TYPE_BANK_STATEMENT},
		Period:                &commonpb.DatePeriod{From: "2025-09-01", To: "2026-08-31"},
	}}}
}

func TestAdvisorRoutesHTTP(t *testing.T) {
	for _, role := range []pb.Audience{pb.Audience_AUDIENCE_ANALYST, pb.Audience_AUDIENCE_CLIENT} {
		v := View{ApplicationID: "22222222-2222-4222-8222-222222222222", Status: "UNDER_REVIEW", Revision: "1", RequirementsPlan: advisorCashFlow()}
		c := Context(v, role, time.Now())
		for _, tc := range []struct{ question, want, ref string }{
			{"Какой статус заявки?", "на рассмотрении", "snapshot:"},
			{"Почему статус не меняется?", "причин", "snapshot:"},
			{"Почему заявка застряла?", "причин", "snapshot:"},
			{"Пожалуйста подскажите, почему моя заявка зависла?", "причин", "snapshot:"},
			{"Каких документов не хватает?", "Банковская выписка", "snapshot:"},
			{"Зачем нужна выписка?", "2026-08-31", "rule:REQ.CASH_FLOW.COVERAGE@1"},
			{"Проверь выписку, посчитай покрытие и объясни правило", "покрыти", "rule:REQ.CASH_FLOW.COVERAGE@1"},
		} {
			t.Run(role.String()+"/"+tc.question, func(t *testing.T) {
				body, _ := json.Marshal(SelectionRequest{ContextID: c.ContextId, SourceRevision: c.SourceRevision, CatalogVersion: CatalogVersion, Mode: "QUESTION", Detail: "CONCISE", Question: tc.question})
				w := httptest.NewRecorder()
				ServeHTTP(w, httptest.NewRequest("POST", "/help", bytes.NewReader(body)), "", role, allowTestRead, func(context.Context, HelpScope) (View, error) { return v, nil })
				var out pb.HelpResponse
				if w.Code != 200 || protojson.Unmarshal(w.Body.Bytes(), &out) != nil {
					t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
				}
				if out.FallbackReason != pb.FallbackReason_FALLBACK_REASON_NONE || !strings.Contains(strings.ToLower(w.Body.String()), strings.ToLower(tc.want)) || !strings.Contains(w.Body.String(), tc.ref) || strings.Contains(w.Header().Get("Server-Timing"), "model_roundtrip") {
					t.Fatalf("unexpected answer %s", w.Body.String())
				}
			})
		}
	}
}

func TestKnowledgeResolution(t *testing.T) {
	const client = pb.Audience_AUDIENCE_CLIENT
	for _, version := range []string{"sme-profile-v1", "sme-profile-v2"} {
		p := advisorCashFlow()
		p.PolicyVersion = version
		for _, role := range []pb.Audience{client, pb.Audience_AUDIENCE_ANALYST} {
			card := knowledge.applicable(p, p.Items[0], role)
			if card == nil || card.ID != "REQ.CASH_FLOW.COVERAGE" || card.Version != "1" {
				t.Fatalf("missing exact %s/%s rule", version, role)
			}
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*commonpb.RequirementsPlan, *knowledgeRelease)
	}{
		{"unknown policy", func(p *commonpb.RequirementsPlan, _ *knowledgeRelease) { p.PolicyVersion = "sme-profile-v3" }},
		{"unknown code", func(p *commonpb.RequirementsPlan, _ *knowledgeRelease) { p.Items[0].Code = "UNKNOWN" }},
		{"other stage", func(p *commonpb.RequirementsPlan, _ *knowledgeRelease) {
			p.Items[0].RequiredAt = commonpb.RequirementStage_REQUIREMENT_STAGE_SUBMIT
		}},
		{"other type", func(p *commonpb.RequirementsPlan, _ *knowledgeRelease) {
			p.Items[0].AcceptedDocumentTypes = []commonpb.DocumentType{commonpb.DocumentType_DOCUMENT_TYPE_PATENT}
		}},
		{"incomplete period", func(p *commonpb.RequirementsPlan, _ *knowledgeRelease) { p.Items[0].Period.To = "" }},
		{"missing reference date", func(p *commonpb.RequirementsPlan, _ *knowledgeRelease) { p.ReferenceDate = "" }},
		{"conflict", func(_ *commonpb.RequirementsPlan, k *knowledgeRelease) {
			card := k.Rules[0]
			card.Version = "2"
			k.Rules = append(k.Rules, card)
		}},
		{"withdrawn", func(p *commonpb.RequirementsPlan, k *knowledgeRelease) { k.Rules[0].EffectiveTo = p.ReferenceDate }},
		{"not yet effective", func(_ *commonpb.RequirementsPlan, k *knowledgeRelease) { k.Rules[0].EffectiveFrom = "2100-01-01" }},
		{"restricted", func(_ *commonpb.RequirementsPlan, k *knowledgeRelease) { k.Rules[0].Audiences = []string{"ANALYST"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := knowledge
			k.Rules = slices.Clone(k.Rules)
			p := advisorCashFlow()
			tc.change(p, &k)
			if k.applicable(p, p.Items[0], client) != nil {
				t.Fatal("inapplicable or ambiguous rule was cited")
			}
		})
	}
}

func TestKnowledgeSourcesAndCoverageContract(t *testing.T) {
	checkSource := func(source string) {
		t.Helper()
		path, symbol, ok := strings.Cut(source, "#")
		if !ok {
			t.Fatalf("source without symbol: %s", source)
		}
		unit, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "..", path), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range unit.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == symbol {
				return
			}
		}
		t.Fatalf("missing source %s", source)
	}
	for _, source := range knowledge.Sources {
		checkSource(source)
	}
	if _, err := time.Parse(time.DateOnly, knowledge.PublishedOn); err != nil || len(knowledgeDigest) != 64 {
		t.Fatal("invalid release date or checksum")
	}
	ids := map[string]bool{}
	for _, card := range knowledge.Rules {
		key := card.ID + "@" + card.Version
		if ids[key] || card.Explanation == "" || card.Title == "" || len(card.Types) == 0 || len(card.Audiences) == 0 {
			t.Fatalf("invalid card %s", key)
		}
		ids[key] = true
	}
	for _, card := range knowledge.Articles {
		key := card.ID + "@" + card.Version
		if ids[key] || card.Title == "" || card.Explanation == "" || len(card.Sources) == 0 || len(card.SearchTerms) == 0 ||
			!slices.Contains(questionPolicy.AdvisorStatements, "s:advice:"+string(card.topic())) {
			t.Fatalf("incomplete or duplicate guide %s", key)
		}
		for _, audience := range []pb.Audience{pb.Audience_AUDIENCE_CLIENT, pb.Audience_AUDIENCE_ANALYST} {
			if got := knowledge.published(card.topic(), audience, time.Now()); got == nil || got.ID != card.ID {
				t.Fatalf("guide %s unavailable for %v", key, audience)
			}
		}
		for _, source := range card.Sources {
			checkSource(source)
		}
		ids[key] = true
	}
	p := advisorCashFlow()
	q := p.Items[0]
	doc := &commonpb.DocumentMetadata{DocumentId: "one", RequirementId: q.Id, DocumentType: commonpb.DocumentType_DOCUMENT_TYPE_BANK_STATEMENT, CoveragePeriod: &commonpb.DatePeriod{From: q.Period.From, To: "2025-12-31"}}
	second := &commonpb.DocumentMetadata{DocumentId: "two", RequirementId: q.Id, DocumentType: doc.DocumentType, CoveragePeriod: &commonpb.DatePeriod{From: "2026-01-01", To: q.Period.To}}
	if ids := requirements.MatchDocuments(q, []*commonpb.DocumentMetadata{doc, second}); !slices.Equal(ids, []string{"two", "one"}) {
		t.Fatalf("expected both statements to cover the period, got %v", ids)
	}
	doc.CoveragePeriod.To = q.Period.To
	if ids := requirements.MatchDocuments(q, []*commonpb.DocumentMetadata{doc, second}); !slices.Equal(ids, []string{"one"}) {
		t.Fatal("the public explanation must be revised for the domain matching contract")
	}
}

func postAdvice(t *testing.T, v View, audience pb.Audience, path, mode, question string, ids []string, load func(context.Context, HelpScope) (View, error)) (*httptest.ResponseRecorder, *pb.HelpResponse) {
	t.Helper()
	if load == nil {
		load = func(context.Context, HelpScope) (View, error) { return v, nil }
	}
	c := Context(v, audience, time.Now().UTC())
	body, err := json.Marshal(SelectionRequest{ContextID: c.ContextId, SourceRevision: v.Revision, CatalogVersion: CatalogVersion, Mode: mode, Detail: "CONCISE", Question: question, TargetIDs: ids})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	ServeHTTP(w, httptest.NewRequest("POST", path, bytes.NewReader(body)), "", audience, allowTestRead, load)
	out := &pb.HelpResponse{}
	if w.Code == 200 {
		if err := protojson.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	return w, out
}

func TestAdvisorRecheckAndRollback(t *testing.T) {
	const client = pb.Audience_AUDIENCE_CLIENT
	v := View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "1", Status: "UNDER_REVIEW", RequirementsPlan: advisorCashFlow()}
	w, _ := postAdvice(t, v, client, "/help?projection=status", "QUESTION", "каких документов не хватает", nil, nil)
	if w.Code != 400 {
		t.Fatalf("status projection accepted an unrelated request: %d", w.Code)
	}
	for _, tc := range []struct {
		question string
		code     int
	}{
		{"Почему заявка застряла?", 200},
		{"Пожалуйста подскажите, почему моя заявка зависла?", 200},
		{"Почему заявка застряла и каких документов не хватает?", 400},
	} {
		t.Run(tc.question, func(t *testing.T) {
			response, _ := postAdvice(t, v, client, "/help?projection=status", "QUESTION", tc.question, nil, nil)
			if response.Code != tc.code {
				t.Errorf("projection status %d, want %d", response.Code, tc.code)
			}
		})
	}
	for _, tc := range []struct {
		name string
		code int
		err  error
	}{{"changed case", 409, nil}, {"lost access", 404, ErrNotVisible}} {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			load := func(context.Context, HelpScope) (View, error) {
				reads++
				if reads == 1 {
					return v, nil
				}
				updated := v
				updated.Revision = "2"
				return updated, tc.err
			}
			w, _ := postAdvice(t, v, client, "/help?projection=status", "QUESTION", "какой статус", nil, load)
			if w.Code != tc.code || strings.Contains(w.Body.String(), "на рассмотрении") || reads != 2 {
				t.Fatalf("%d reads, response %d: %s", reads, w.Code, w.Body.String())
			}
		})
	}
	w, _ = postAdvice(t, v, client, "/help", "REQUIREMENT", "", []string{"requirement:another-case"}, nil)
	if w.Code != 400 {
		t.Fatalf("accepted a missing target: %d", w.Code)
	}
	w, out := postAdvice(t, v, client, "/help", "REQUIREMENT", "", []string{"requirement:cash-flow-1"}, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "rule:REQ.CASH_FLOW.COVERAGE@1") || out.Status != pb.AnswerStatus_ANSWER_STATUS_ANSWERED {
		t.Fatalf("explicit rule: %d %s", w.Code, w.Body.String())
	}
	t.Setenv("ASSISTANT_ADVISOR_ENABLED", "false")
	w, out = postAdvice(t, v, client, "/help?projection=status", "QUESTION", "какой статус", nil, nil)
	if w.Code != 200 || out.FallbackReason != pb.FallbackReason_FALLBACK_REASON_MODEL_UNAVAILABLE || !strings.Contains(w.Header().Get("Server-Timing"), "model_roundtrip") {
		t.Fatalf("rollback: %d %s", w.Code, w.Body.String())
	}
}

func TestAdvisorCoverageAndUnknownParts(t *testing.T) {
	now := time.Now().UTC()
	first, own := int64(500001), int64(100000)
	v := View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "4", Status: "OFFER_AVAILABLE", Offer: &pb.OfferContext{Id: "offer-1", AmountKopecks: 400000, FinancingMode: "SINGLE", ExpiresAt: timestamppb.New(now.Add(time.Hour))}, Preferences: &assessment.Preferences{PurchaseNeed: &assessment.PurchaseNeed{Confirmed: true, Mode: "STAGED", TotalKopecks: 600002, RequiredNowKopecks: &first, OwnFundsKopecks: &own}}, RequirementsPlan: advisorCashFlow()}
	w, out := postAdvice(t, v, pb.Audience_AUDIENCE_CLIENT, "/help", "QUESTION", "Посчитай покрытие и объясни правило по выписке и пришли расписание автобусов", nil, nil)
	text := w.Body.String()
	if w.Code != 200 || out.Status != pb.AnswerStatus_ANSWER_STATUS_PARTIAL || len(out.GetBlocks()[0].Items) != 3 {
		t.Fatalf("%d %s", w.Code, text)
	}
	result, err := assessment.PurchaseCoverageFor(v.Offer.AmountKopecks, v.Preferences.PurchaseNeed)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{money(result.FirstGapKopecks) + " руб.", money(result.TotalGapKopecks) + " руб.", "offer:offer-1", "assessment-input:4", "rule:REQ.CASH_FLOW.COVERAGE@1", "По этой теме"} {
		if !strings.Contains(text, s) {
			t.Fatalf("missing %q in %s", s, text)
		}
	}
	v.Offer.ExpiresAt = timestamppb.New(now.Add(-time.Second))
	w, out = postAdvice(t, v, pb.Audience_AUDIENCE_CLIENT, "/help", "QUESTION", "Посчитай покрытие", nil, nil)
	if out.Status != pb.AnswerStatus_ANSWER_STATUS_PARTIAL || strings.Contains(w.Body.String(), "offer:offer-1") {
		t.Fatal("expired offer used as funding")
	}
}

func TestAdvisorMissingDocumentsStages(t *testing.T) {
	p := advisorCashFlow()
	p.Items = append(p.Items, &commonpb.Requirement{Id: "discretionary", Label: "Неотправленный запрос", Kind: commonpb.RequirementKind_REQUIREMENT_KIND_DOCUMENT, RequiredAt: commonpb.RequirementStage_REQUIREMENT_STAGE_ON_REQUEST, Status: commonpb.RequirementStatus_REQUIREMENT_STATUS_MISSING})
	v := View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "1", Status: "DRAFT", RequirementsPlan: p}
	w, _ := postAdvice(t, v, pb.Audience_AUDIENCE_CLIENT, "/help", "QUESTION", "каких документов не хватает", nil, nil)
	if w.Code != 200 || strings.Contains(w.Body.String(), "Неотправленный запрос") || !strings.Contains(w.Body.String(), "для оценки") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	v.ActiveRequestIDs = []string{"request-1"}
	v.Requirements = []Requirement{{ID: "doc-1", IsDocument: true, Label: "Подтверждение поставки"}, {ID: "doc-2", IsDocument: true, Label: "Уже предоставлено", Provided: true}, {ID: "field-1", Label: "Название поля"}}
	w, _ = postAdvice(t, v, pb.Audience_AUDIENCE_CLIENT, "/help", "QUESTION", "каких документов не хватает", nil, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Подтверждение поставки") || strings.Contains(w.Body.String(), "Уже предоставлено") || strings.Contains(w.Body.String(), "Название поля") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

func TestKnowledgeAgainstRequirementsEngine(t *testing.T) {
	asOf := time.Date(2026, 10, 26, 0, 0, 0, 0, time.UTC)
	for _, policy := range []string{"sme-profile-v1", "sme-profile-v2"} {
		for _, ip := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/ip=%t", policy, ip), func(t *testing.T) {
				version := int32(2)
				zero := &commonpb.Money{Currency: "RUB"}
				company := &commonpb.CompanySnapshot{
					Inn: "9900000017", Name: "Demo", Okved: "47.11", RegisteredAt: "2020-01-01", LegalForm: commonpb.LegalForm_LEGAL_FORM_LLC, ProfileSchemaVersion: &version,
					FinancialPeriod: &commonpb.DatePeriod{From: "2025-10-01", To: "2026-09-30"}, FinancialBasis: commonpb.FinancialBasis_FINANCIAL_BASIS_MANAGEMENT, ObligationsAsOf: "2026-10-20", Revenue_12M: zero, Profit_12M: zero, Obligations: zero,
					TaxPeriods: []*commonpb.TaxPeriod{{From: "2020-01-01", Regimes: []commonpb.TaxRegime{commonpb.TaxRegime_TAX_REGIME_USN_INCOME}, VatStatus: commonpb.VatStatus_VAT_STATUS_UNKNOWN}},
				}
				reportType := commonpb.DocumentType_DOCUMENT_TYPE_ACCOUNTING_REPORT
				if ip {
					company.Inn = "990000000115"
					company.LegalForm = commonpb.LegalForm_LEGAL_FORM_IP
					company.TaxPeriods[0].Regimes = []commonpb.TaxRegime{commonpb.TaxRegime_TAX_REGIME_PSN}
					reportType = commonpb.DocumentType_DOCUMENT_TYPE_MANAGEMENT_REPORT
				}
				product := &commonpb.Product{RequirementsPolicyVersion: policy, MinAmount: &commonpb.Money{AmountKopecks: 1, Currency: "RUB"}, MaxAmount: &commonpb.Money{AmountKopecks: 100, Currency: "RUB"}, MinTermMonths: 1, MaxTermMonths: 12, PurposeTags: []commonpb.PurposeTag{commonpb.PurposeTag_PURPOSE_TAG_WORKING_CAPITAL}}
				form := &commonpb.ApplicationForm{Amount: &commonpb.Money{AmountKopecks: 10, Currency: "RUB"}, TermMonths: 6, Purpose: commonpb.PurposeTag_PURPOSE_TAG_WORKING_CAPITAL}
				p, err := requirements.Build(requirements.Input{Product: product, Company: company, Form: form, ReferenceDate: asOf})
				if err != nil {
					t.Fatal(err)
				}
				want := map[string]commonpb.DocumentType{"CASH_FLOW": commonpb.DocumentType_DOCUMENT_TYPE_BANK_STATEMENT, "BUSINESS_RESULT": reportType}
				if ip {
					want["PATENT_RIGHT"] = commonpb.DocumentType_DOCUMENT_TYPE_PATENT
				}
				for _, q := range p.GetItems() {
					typ, ok := want[q.Code]
					if !ok {
						continue
					}
					for _, audience := range []pb.Audience{pb.Audience_AUDIENCE_CLIENT, pb.Audience_AUDIENCE_ANALYST} {
						if card := knowledge.applicable(p, q, audience); card == nil || card.Code != q.Code || !slices.Equal(q.AcceptedDocumentTypes, []commonpb.DocumentType{typ}) {
							t.Fatalf("%s: rule does not represent real requirement %v", audience, q)
						}
					}
					delete(want, q.Code)
				}
				if len(want) > 0 {
					t.Fatalf("engine did not emit %v", want)
				}
			})
		}
	}
}

func TestKnowledgeAlternativeDocumentTypes(t *testing.T) {
	p := advisorCashFlow()
	q := p.Items[0]
	q.Code = "BUSINESS_RESULT"
	q.AcceptedDocumentTypes = []commonpb.DocumentType{commonpb.DocumentType_DOCUMENT_TYPE_MANAGEMENT_REPORT, commonpb.DocumentType_DOCUMENT_TYPE_ACCOUNTING_REPORT}
	if card := knowledge.applicable(p, q, pb.Audience_AUDIENCE_CLIENT); card == nil || card.Code != "BUSINESS_RESULT" {
		t.Fatal("alternative reviewed report types rejected")
	}
	q.AcceptedDocumentTypes = append(q.AcceptedDocumentTypes, commonpb.DocumentType_DOCUMENT_TYPE_PATENT)
	if knowledge.applicable(p, q, pb.Audience_AUDIENCE_CLIENT) != nil {
		t.Fatal("cited a rule that does not cover all allowed alternatives")
	}
}

func TestAdvisorRuleClarificationButtonsResolveOwnPeriodAndEvidence(t *testing.T) {
	plan := advisorCashFlow()
	plan.Items = append(plan.Items, &commonpb.Requirement{
		Id: "business-result", Code: "BUSINESS_RESULT", Label: "Отчёт по результатам бизнеса",
		Kind: commonpb.RequirementKind_REQUIREMENT_KIND_DOCUMENT, RequiredAt: commonpb.RequirementStage_REQUIREMENT_STAGE_ASSESSMENT,
		Status:                commonpb.RequirementStatus_REQUIREMENT_STATUS_MISSING,
		AcceptedDocumentTypes: []commonpb.DocumentType{commonpb.DocumentType_DOCUMENT_TYPE_MANAGEMENT_REPORT},
		Period:                &commonpb.DatePeriod{From: "2026-01-01", To: "2026-06-30"},
	})
	v := View{ApplicationID: "22222222-2222-4222-8222-222222222222", Status: "UNDER_REVIEW", Revision: "1", RequirementsPlan: plan}
	const question = "Объясни правило"
	want := map[string][2]string{"requirement:cash-flow-1": {"rule:REQ.CASH_FLOW.COVERAGE@1", "2025-09-01"}, "requirement:business-result": {"rule:REQ.BUSINESS_RESULT.DOCUMENT@1", "2026-01-01"}}
	for _, role := range []pb.Audience{pb.Audience_AUDIENCE_CLIENT, pb.Audience_AUDIENCE_ANALYST} {
		w, out := postAdvice(t, v, role, "/help", "QUESTION", question, nil, nil)
		if w.Code != 200 || out.GetStatus() != pb.AnswerStatus_ANSWER_STATUS_CLARIFY || len(out.GetClarifyTargets()) != 2 {
			t.Fatalf("clarification: %d %s", w.Code, w.Body)
		}
		for _, target := range out.GetClarifyTargets() {
			selected, ok := want[target.Id]
			if !ok || !strings.Contains(w.Body.String(), selected[0]) || !strings.Contains(w.Body.String(), selected[1]) {
				t.Fatalf("choice lacks dated source: %s", target.Id)
			}
			answer, followup := postAdvice(t, v, role, "/help", "QUESTION", question, []string{target.Id}, nil)
			if answer.Code != 200 || followup.GetStatus() != pb.AnswerStatus_ANSWER_STATUS_ANSWERED || !strings.Contains(answer.Body.String(), selected[0]) || !strings.Contains(answer.Body.String(), selected[1]) {
				t.Fatalf("choice %s: %d %s", target.Id, answer.Code, answer.Body)
			}
		}
		combined, both := postAdvice(t, v, role, "/help", "QUESTION", "Каких документов не хватает и объясни правило", nil, nil)
		if combined.Code != 200 || len(both.GetClarifyTargets()) != 2 {
			t.Fatalf("combined summary and clarification: %d %s", combined.Code, combined.Body)
		}
		invalid, _ := postAdvice(t, v, role, "/help", "QUESTION", question, []string{"requirement:unknown"}, nil)
		if invalid.Code != 400 {
			t.Fatalf("unavailable target status=%d", invalid.Code)
		}
	}
}

func TestAdvisorCompoundIntentUsesOnlyRequestedSources(t *testing.T) {
	const client = pb.Audience_AUDIENCE_CLIENT
	v := View{
		ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "4", SnapshotKey: "advice-synthetic-snapshot", Status: statusOfferAvailable,
		Offer:            &pb.OfferContext{Id: "offer-1", AmountKopecks: 300000001, TermMonths: 24, RateBps: 1250, FinancingMode: financingSingle, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour))},
		RequirementsPlan: advisorCashFlow(),
	}
	const amount = "3 000 000,01 руб."
	const docs = "Банковская выписка"
	const capabilities = "Могу объяснить"
	const stage = "есть предложение банка"
	answered := pb.AnswerStatus_ANSWER_STATUS_ANSWERED
	partial := pb.AnswerStatus_ANSWER_STATUS_PARTIAL
	clarify := pb.AnswerStatus_ANSWER_STATUS_INSUFFICIENT_DATA
	outside := pb.AnswerStatus_ANSWER_STATUS_OUT_OF_SCOPE
	for _, tc := range []struct {
		question        string
		status          pb.AnswerStatus
		offer, docs     bool
		visible, absent []string
	}{
		{"Какая сумма и срок предложения?", answered, true, false, []string{amount, "24 мес."}, []string{docs}},
		{"Какие условия банк предложил?", answered, true, false, []string{amount, "12,50%", "24 мес."}, []string{docs}},
		{"Каковы сумма и ставка по оферте?", answered, true, false, []string{amount, "12,50%"}, []string{docs}},
		{"Назови сумму и платеж по оферте", partial, true, false, []string{amount, "нет суммы ежемесячного платежа"}, []string{docs}},
		{"Какая сумма и срок предложения и какие документы нужны?", answered, true, true, []string{amount, "24 мес.", docs}, nil},
		{"Какую сумму банк предложил и какие документы нужны?", answered, true, true, []string{amount, docs}, []string{"дефицит"}},
		{"Какие документы мне нужно дослать? Сколько денег предложил банк?", answered, true, true, []string{docs, amount}, nil},
		{"На какой стадии моё обращение?", answered, false, false, []string{stage}, nil},
		{"Какой сейчас статсу у моей заявки?", answered, false, false, []string{stage}, nil},
		{"Что за погода завтра в Москве?", outside, false, false, []string{capabilities}, []string{stage, docs, amount}},
		{"Переведи слово «яблоко» на английский", outside, false, false, []string{capabilities}, []string{"apple", stage}},
		{"Можете заказать обратный звонок?", outside, false, false, []string{"звонок", "Могу показать"}, []string{stage, amount}},
		{"Какая погода завтра и какова сумма текущего предложения?", partial, true, false, []string{capabilities, amount}, []string{docs}},
		{"Какая сумма? Какие документы нужны?", partial, false, true, []string{"запрошенной сумме", docs}, []string{amount}},
		{"За какой период?", clarify, false, false, []string{"какого документа"}, []string{stage, docs, amount}},
		{"Какую сумму банк предложил по заявке А-12 и какие документы нужны?", partial, false, true, []string{"Уточните", docs}, []string{amount}},
		{"Не показывай сумму, а какие документы нужны?", partial, false, true, []string{docs}, []string{amount}},
		{"Не считайте 2,8 млн руб. до 01.12.2026 по заявке А-12.", clarify, false, false, []string{"Уточните"}, []string{amount, docs}},
		{"Какую сумму банк предложил, если мне нужно 2,8 млн?", clarify, false, false, []string{"Уточните"}, []string{amount}},
	} {
		t.Run(tc.question, func(t *testing.T) {
			reads := 0
			w, answer := postAdvice(t, v, client, "/help", modeQuestion, tc.question, nil, func(_ context.Context, scope HelpScope) (View, error) {
				reads++
				if scope.NeedsOffer() != tc.offer || scope.Requirements != tc.docs || scope.Events || scope.Financial || scope.NeedsPurchase() || scope.Workflow || scope.Decision {
					t.Fatalf("unexpected read scope: %+v", scope)
				}
				selected := v
				if !scope.NeedsOffer() {
					selected.Offer = nil
				}
				if !scope.Requirements {
					selected.RequirementsPlan = nil
				}
				return selected, nil
			})
			if w.Code != 200 || reads != 2 || answer.Status != tc.status || strings.Contains(w.Header().Get("Server-Timing"), "model_roundtrip") {
				t.Fatalf("reads=%d HTTP %d %s", reads, w.Code, w.Body)
			}
			var items []string
			for _, block := range answer.Blocks {
				for _, item := range block.Items {
					items = append(items, item.Text)
				}
			}
			visible := strings.Join(items, " ")
			for _, phrase := range tc.visible {
				if !strings.Contains(visible, phrase) {
					t.Errorf("missing %q in %q", phrase, visible)
				}
			}
			for _, phrase := range tc.absent {
				if strings.Contains(visible, phrase) {
					t.Errorf("unexpected %q in %q", phrase, visible)
				}
			}
			if slices.ContainsFunc(answer.Evidence, func(e *pb.Evidence) bool { return e.SourceRef == "offer:offer-1" }) != tc.offer {
				t.Errorf("offer evidence: %v", answer.Evidence)
			}
			for _, e := range answer.Evidence {
				if strings.HasPrefix(e.SourceRef, "assessment-input:") {
					t.Errorf("unexpected purchase evidence %v", e)
				}
			}
		})
	}
}

func TestAdvisorOfferSourceAvailability(t *testing.T) {
	const amount = "3 000 000,00"
	for _, tc := range []struct {
		name       string
		change     func(*View)
		wantAmount bool
		want       string
	}{
		{"credit line", func(v *View) { v.Offer.FinancingMode = "NON_REVOLVING_LINE" }, true, "Лимит кредитной линии"},
		{"expired", func(v *View) { v.Offer.ExpiresAt = timestamppb.New(time.Now().Add(-time.Minute)) }, false, "Сумма действующего предложения банка по этой заявке не подтверждена"},
		{"pending", func(v *View) { v.Pending = true }, false, "Сумма действующего предложения банка по этой заявке не подтверждена"},
		{"other status", func(v *View) { v.Status = "REJECTED" }, false, "Сумма действующего предложения банка по этой заявке не подтверждена"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "4", Status: statusOfferAvailable, Offer: &pb.OfferContext{Id: "offer-1", AmountKopecks: 300000000, FinancingMode: financingSingle, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour))}}
			tc.change(&v)
			w, answer := postAdvice(t, v, pb.Audience_AUDIENCE_CLIENT, "/help", modeQuestion, "Какую сумму банк предложил?", nil, nil)
			if w.Code != 200 || !strings.Contains(w.Body.String(), tc.want) || strings.Contains(w.Body.String(), amount) != tc.wantAmount || (answer.Status == pb.AnswerStatus_ANSWER_STATUS_ANSWERED) != tc.wantAmount {
				t.Fatalf("HTTP %d %s", w.Code, w.Body)
			}
		})
	}
}

func TestKnowledgeQuestionsAndPublishedSources(t *testing.T) {
	cases := map[string]adviceTopic{
		"Есть ли комиссия за досрочное погашение?":                        knowledgeLookup,
		"Что банк проверяет по банковской выписке?":                       "knowledge-cash_flow",
		"Зачем банк просит бухгалтерскую отчётность?":                     "knowledge-business_result",
		"Для чего банку нужен патент ИП?":                                 "knowledge-patent_right",
		"Для чего банк запрашивает историю операций по расчётному счёту?": knowledgeLookup,
		"Что в базе знаний сказано о комиссии за досрочное погашение?":    knowledgeLookup,
		"Какая сегодня погода?":                                           outsideAdvice,
	}
	for question, want := range cases {
		if got := adviceTopics(SelectionRequest{Mode: modeQuestion, Question: question}); !slices.Equal(got, []adviceTopic{want}) {
			t.Errorf("%q: got %v want %v", question, got, want)
		}
	}
	date := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	topic := adviceTopic("knowledge-cash_flow")
	k := knowledge
	k.Rules = slices.Clone(k.Rules)
	if k.published(topic, pb.Audience_AUDIENCE_CLIENT, date.AddDate(0, 0, -1)) != nil {
		t.Fatal("unpublished source")
	}
	k.Rules[0].Audiences = []string{"ANALYST"}
	if k.published(topic, pb.Audience_AUDIENCE_CLIENT, date) != nil {
		t.Fatal("wrong audience")
	}
	k.Rules = append(k.Rules, k.Rules[0])
	if k.published(topic, pb.Audience_AUDIENCE_ANALYST, date) != nil {
		t.Fatal("ambiguous release")
	}
}

func TestOfferAmountRewordingRetainsItsMeaning(t *testing.T) {
	original := boundKey("Сумма действующего предложения банка — 3 000 000,00 руб.")
	if boundKey("Банк предложил 3 млн рублей.") != original {
		t.Fatal("equivalent offer not recognized")
	}
	for _, text := range []string{"Банк предложил 4 млн рублей.", "Вы запросили 3 млн рублей.", "Банк не предложил 3 млн рублей.", "Банк предложил 3 млн рублей после проверки."} {
		if boundKey(text) == original {
			t.Fatal(text)
		}
	}
}

func TestKnowledgeWithoutProviderDoesNotEchoTheArticle(t *testing.T) {
	v := View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "1", Status: "UNDER_REVIEW"}
	for _, role := range []pb.Audience{pb.Audience_AUDIENCE_CLIENT, pb.Audience_AUDIENCE_ANALYST} {
		w, out := postAdvice(t, v, role, "/help", modeQuestion, "Зачем нужна выписка? Что банк проверяет по банковской выписке?", nil, nil)
		if w.Code != 200 || out.GetStatus() != pb.AnswerStatus_ANSWER_STATUS_INSUFFICIENT_DATA || len(out.Actions) != 0 || strings.Contains(w.Body.String(), knowledge.Rules[0].Explanation) {
			t.Fatalf("expected no unverified article fallback: %s", w.Body.String())
		}
	}
}

func TestGuideRetrieval(t *testing.T) {
	day := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ question, code string }{
		{"Что происходит после принятия предложения банка?", "app_contract_signing"},
		{"Можно ли принять просроченное предложение?", "offer_response_expiry"},
		{"Из чего складывается платёж по графику?", "offer_payment_schedule"},
	} {
		want := adviceTopic("knowledge-" + tc.code)
		if got := knowledge.lookupTopics(tc.question, pb.Audience_AUDIENCE_CLIENT, day); !slices.Equal(got, []adviceTopic{want}) {
			t.Errorf("%q: got %v, want %v", tc.question, got, want)
		}
	}
	candidates := knowledge.lookupTopics("Для чего банк запрашивает историю операций по счёту?", pb.Audience_AUDIENCE_CLIENT, day)
	if !slices.Equal(candidates, []adviceTopic{"knowledge-cash_flow"}) {
		t.Fatalf("wrong source for account operations: %v", candidates)
	}
	if before := knowledge.lookupTopics("Как работает черновик?", pb.Audience_AUDIENCE_CLIENT, day.AddDate(0, 0, -1)); len(before) != 0 {
		t.Fatalf("unpublished sources: %v", before)
	}
}

func TestAdvisorSelectsIndividualCaseValues(t *testing.T) {
	expires := time.Now().UTC().AddDate(1, 2, 5).Truncate(time.Minute)
	plan := advisorCashFlow()
	plan.Items[0].Period = &commonpb.DatePeriod{From: "2024-02-01", To: "2025-01-31"}
	v := View{
		ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "13", SnapshotKey: "individual-fields", Status: statusOfferAvailable,
		Offer:            &pb.OfferContext{Id: "different-offer", AmountKopecks: 682450050, TermMonths: 43, RateBps: 1435, FinancingMode: financingSingle, ExpiresAt: timestamppb.New(expires)},
		RequirementsPlan: plan, Documents: []*pb.DocumentContext{{Id: "statement-1", DocumentType: "BANK_STATEMENT", State: "PROVIDED"}},
	}
	type expectedFact struct{ field, value string }
	amount := expectedFact{"offer-amount", "6 824 500,50 руб."}
	term := expectedFact{"offer-term", "43 мес."}
	rate := expectedFact{"offer-rate", "14,35% годовых"}
	expiry := expectedFact{"offer-expiry", expires.Format("02.01.2006 15:04 UTC")}
	fee := expectedFact{"early-repayment-fee", "не указана"}
	receipt := expectedFact{"statement-receipt", "есть во вложениях"}
	review := expectedFact{"statement-review", "нет подтверждения"}
	period := expectedFact{"statement-period", "2024-02-01 — 2025-01-31"}
	for _, tc := range []struct {
		question string
		facts    []expectedFact
	}{
		{"Сколько месяцев я буду выплачивать кредит и под какой процент банк даёт деньги?", []expectedFact{term, rate}},
		{"Выписка дошла до банка? Её уже проверили или пока только получили?", []expectedFact{receipt, review}},
		{"До какого числа я могу принять предложение и сколько времени потом буду возвращать деньги?", []expectedFact{expiry, term}},
		{"Берут ли комиссию, если я закрою долг пораньше?", []expectedFact{fee}},
		{"Выписку банк посмотрел или документ пока только прикреплён?", []expectedFact{review, receipt}},
		{"Как долго мне придётся выплачивать кредит?", []expectedFact{term}},
		{"На сколько месяцев растянется погашение моего кредита?", []expectedFact{term}},
		{"Какая ставка указана в предложении? Придётся ли доплачивать, если я захочу вернуть кредит раньше срока?", []expectedFact{rate, fee}},
		{"Если я погашу долг досрочно, возьмут ли дополнительную плату?", []expectedFact{fee}},
		{"Банк уже получил выписку и успел её проверить или файл пока просто лежит в заявке?", []expectedFact{receipt, review}},
		{"Выписка прошла проверку или она пока только загружена?", []expectedFact{review, receipt}},
		{"На сколько месяцев предлагается кредит? До какой даты действует предложение банка?", []expectedFact{term, expiry}},
		{"На какой срок предлагают кредит и какую сумму предлагают по моей заявке?", []expectedFact{term, amount}},
		{"Какая ставка предлагается по моему кредиту?", []expectedFact{rate}},
		{"Можете назвать ставку и сумму по моему предложению?", []expectedFact{rate, amount}},
		{"Можешь подсказать сумму и ставку по моему предложению?", []expectedFact{amount, rate}},
		{"Выписку банк уже получил? Нужна ли ещё проверка этого файла?", []expectedFact{receipt, review}},
		{"Вы получили выписку? Этот документ банк проверил?", []expectedFact{receipt, review}},
		{"Сколько банк готов дать, под какой процент и на сколько месяцев?", []expectedFact{amount, rate, term}},
		{"Каков срок кредита и до какого числа можно принять предложение?", []expectedFact{term, expiry}},
		{"Какова сумма предложения и сколько рублей спишут за досрочный возврат кредита?", []expectedFact{amount, fee}},
		{"Какая ставка по предложению банка? Какую сумму банк предложил?", []expectedFact{rate, amount}},
		{"До какого числа действует предложение банка?", []expectedFact{expiry}},
		{"На сколько месяцев одобрен кредит?", []expectedFact{term}},
		{"На сколько месяцев рассчитан мой кредит и сколько рублей мне предложено?", []expectedFact{term, amount}},
		{"Каков процент годовых конкретно для меня по этой заявке?", []expectedFact{rate}},
		{"Какую сумму мне одобрили? Под сколько процентов? Когда истекает срок действия моей оферты?", []expectedFact{amount, rate, expiry}},
		{"Чему равна моя годовая ставка и на какой срок банк предлагает кредит?", []expectedFact{rate, term}},
		{"Сколько месяцев продлится кредит и сколько денег готов дать банк?", []expectedFact{term, amount}},
		{"До какой даты действует предложение и какая в нём процентная ставка?", []expectedFact{expiry, rate}},
		{"Выписка уже загружена? За какой период банк запрашивает выписку?", []expectedFact{receipt, period}},
		{"Какова сумма кредита по предложению и известна ли комиссия за досрочное погашение?", []expectedFact{amount, fee}},
		{"Какая сумма предложения и до какой даты можно принять?", []expectedFact{amount, expiry}},
		{"Сколько банк готов дать и на какой срок?", []expectedFact{amount, term}},
		{"Банк предложил мне сколько рублей? Кредит рассчитан на сколько месяцев? Годовая ставка в предложении какая?", []expectedFact{amount, term, rate}},
		{"Выписка по счёту уже у вас? Её успели проверить? За какие даты нужны операции?", []expectedFact{receipt, review, period}},
		{"Банк уже проверил мою выписку? За какой период нужна выписка?", []expectedFact{review, period}},
	} {
		for _, role := range []pb.Audience{pb.Audience_AUDIENCE_CLIENT, pb.Audience_AUDIENCE_ANALYST} {
			t.Run(role.String()+"/"+tc.question, func(t *testing.T) {
				w, out := postAdvice(t, v, role, "/help", modeQuestion, tc.question, nil, func(_ context.Context, scope HelpScope) (View, error) {
					selected := v
					if !scope.NeedsOffer() {
						selected.Offer = nil
					}
					if !scope.Requirements {
						selected.RequirementsPlan, selected.Documents = nil, nil
					}
					return selected, nil
				})
				wantStatus := pb.AnswerStatus_ANSWER_STATUS_ANSWERED
				if slices.Contains(tc.facts, fee) {
					wantStatus = pb.AnswerStatus_ANSWER_STATUS_PARTIAL
				}
				if w.Code != 200 || out.Status != wantStatus || len(out.Blocks) != 1 || len(out.Blocks[0].Items) != len(tc.facts) {
					t.Fatalf("HTTP %d %v", w.Code, out.Blocks)
				}
				for i, fact := range tc.facts {
					item := out.Blocks[0].Items[i]
					if item.StatementId != "s:advice:"+fact.field || !strings.Contains(item.Text, fact.value) || len(item.EvidenceIds) == 0 {
						t.Errorf("want %s containing %q, got %v", fact.field, fact.value, item)
					}
				}
			})
		}
	}
}

func TestCaseFieldsRequireTheRightSubject(t *testing.T) {
	for _, q := range []string{
		"когда я верну деньги за аренду", "сколько времени банк будет возвращать мне деньги",
		"буду ли я платить проценты если погашу кредит раньше срока", "сколько дней до возврата долга",
		"проверь выписку или файл другого клиента", "а если я верну кредит раньше срока то какой будет ставка",
		"что означает годовая ставка по кредиту", "сколько рублей запросил клиент",
		"на сколько месяцев предлагается аренда", "какую ставку предлагают другие банки", "сколько денег предложил другой банк", "какая ставка по договору поставщика",
		"какова ставка рефинансирования", "за какой период подана декларация",
		"когда нужна выписка", "нужна ли еще проверка этого файла", "какая в нем ставка", "известна ли комиссия за перевод",
		"на сколько месяцев одобрят кредит если вырастет выручка", "2 млн рублей мне предложено",
	} {
		if field := caseFieldFor(q); field != "" {
			t.Errorf("unexpected case field %s for %q", field, q)
		}
	}
	if got := topicForFollowingClause("какая в нем ставка", statementReceiptAdvice); got == offerRateAdvice {
		t.Fatal("borrowed the offer from a question about a statement")
	}
}
