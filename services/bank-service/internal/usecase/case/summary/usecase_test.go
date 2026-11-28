package summary

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/model"
)

type repositoryStub struct {
	caseItem model.Case
	found    bool
}

func (r repositoryStub) GetSummary(context.Context, uuid.UUID) (model.Case, bool, error) {
	return r.caseItem, r.found, nil
}

type assistantStub struct {
	candidates []string
	focus      uint32
	err        error
}

func (a *assistantStub) Focus(_ context.Context, candidates []string) (uint32, error) {
	a.candidates = candidates
	return a.focus, a.err
}

func TestSummaryUsesMinimalCaseFacts(t *testing.T) {
	id := uuid.New()
	caseItem := model.Case{
		ID: id, ProductName: "Оборотный кредит", Status: model.CaseStatusManualReview,
		Application:    model.SubmittedApplication{Purpose: "WORKING_CAPITAL"},
		Score:          &model.ScoreResult{AssessmentStatus: "ASSESSED", Grade: "B", Reasons: []model.ScoreReason{{Code: "NO_OVERDUE", Description: "Нет просрочек"}}},
		TriggeredRules: []string{"REVIEW_REQUIRED"},
		Company:        model.Company{INN: "7707083893", Name: "Internal company name"},
	}
	assistant := &assistantStub{focus: 2}
	result, err := New(repositoryStub{caseItem: caseItem, found: true}, assistant).Execute(context.Background(), id)
	if err != nil || !strings.HasPrefix(result.Text, "Текущий этап") || result.Source != "assistant" {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
	if len(assistant.candidates) != 5 || strings.Contains(strings.Join(assistant.candidates, " "), caseItem.Company.INN) {
		t.Fatalf("unexpected candidate projection: %v", assistant.candidates)
	}
}

func TestSummaryFallsBackWhenAssistantFails(t *testing.T) {
	caseItem := model.Case{
		ID: uuid.New(), ProductName: "Оборотный кредит", Status: model.CaseStatusScoring,
		Application: model.SubmittedApplication{Purpose: "WORKING_CAPITAL"},
		Score:       &model.ScoreResult{AssessmentStatus: "ASSESSED", Grade: "B"},
		Company:     model.Company{INN: "7707083893"},
	}
	assistant := &assistantStub{err: errors.New("unavailable")}
	result, err := New(repositoryStub{caseItem: caseItem, found: true}, assistant).Execute(context.Background(), caseItem.ID)
	if err != nil || result.Source != "template" || !strings.Contains(result.Text, "Скоринговый грейд — B.") ||
		!strings.Contains(result.Text, "Текущий этап — «Расчёт скоринговой оценки».") ||
		strings.Contains(result.Text, "Продукт:") {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
	if strings.Contains(result.Text, caseItem.Company.INN) || strings.Contains(result.Text, "одобр") {
		t.Fatalf("fallback claims extra facts: %q", result.Text)
	}
}

func TestUnknownRuleDoesNotLeakCode(t *testing.T) {
	caseItem := model.Case{
		ID: uuid.New(), Status: model.CaseStatusManualReview,
		TriggeredRules: []string{"NEW_RULE"},
	}
	facts := factsFromCase(caseItem)
	text := template(facts)
	if len(facts.RuleFacts) != 1 || facts.RuleFacts[0].Description == "" ||
		strings.Contains(text, "NEW_RULE") || !strings.Contains(text, "проверки аналитиком") {
		t.Fatalf("unexpected facts or template: %+v, %q", facts, text)
	}
}

func TestSummaryReturnsNotFoundWithoutAssistantCall(t *testing.T) {
	assistant := &assistantStub{}
	_, err := New(repositoryStub{}, assistant).Execute(context.Background(), uuid.New())
	if !errors.Is(err, ErrNotFound) || len(assistant.candidates) != 0 {
		t.Fatalf("error = %v, candidates = %+v", err, assistant.candidates)
	}
}
