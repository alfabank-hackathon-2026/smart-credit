package assistanthelp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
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
	for _, source := range knowledge.Sources {
		path, symbol, ok := strings.Cut(source, "#")
		if !ok {
			t.Fatalf("source without symbol: %s", source)
		}
		data, err := os.ReadFile(filepath.Join("..", "..", path))
		if err != nil || !bytes.Contains(data, []byte("func "+symbol+"(")) {
			t.Fatalf("missing source %s: %v", source, err)
		}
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
	p := advisorCashFlow()
	q := p.Items[0]
	doc := &commonpb.DocumentMetadata{DocumentId: "one", RequirementId: q.Id, DocumentType: commonpb.DocumentType_DOCUMENT_TYPE_BANK_STATEMENT, CoveragePeriod: &commonpb.DatePeriod{From: q.Period.From, To: "2025-12-31"}}
	second := &commonpb.DocumentMetadata{DocumentId: "two", RequirementId: q.Id, DocumentType: doc.DocumentType, CoveragePeriod: &commonpb.DatePeriod{From: "2026-01-01", To: q.Period.To}}
	if ids := requirements.MatchDocuments(q, []*commonpb.DocumentMetadata{doc, second}); len(ids) != 0 {
		t.Fatal("the public explanation must be revised for cumulative coverage")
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
	for _, s := range []string{money(result.FirstGapKopecks) + " руб.", money(result.TotalGapKopecks) + " руб.", "offer:offer-1", "assessment-input:4", "rule:REQ.CASH_FLOW.COVERAGE@1", "уточнения"} {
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
