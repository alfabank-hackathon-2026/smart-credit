package decide

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/model"
)

func TestValidateDecisionShapes(t *testing.T) {
	base := Input{CaseID: uuid.New(), AnalystID: uuid.New(), IdempotencyKey: uuid.New(), ExpectedVersion: 2, Comment: "Internal review", Outcome: "APPROVE", Offer: &Offer{ProductID: uuid.New(), AmountKopecks: 100000000, TermMonths: 12, RateBPS: 1600}}
	tests := []struct {
		name   string
		change func(*Input)
		valid  bool
	}{
		{"approve", func(*Input) {}, true},
		{"offer exceeds safe integer", func(i *Input) { offer := *i.Offer; offer.AmountKopecks = 9007199254740992; i.Offer = &offer }, false},
		{"offer at safe integer boundary", func(i *Input) { offer := *i.Offer; offer.AmountKopecks = 9007199254740991; i.Offer = &offer }, true},
		{"missing comment", func(i *Input) { i.Comment = " " }, false},
		{"comment counts supplementary characters", func(i *Input) { i.Comment = strings.Repeat("🧾", 2000) }, true},
		{"comment exceeds code point limit", func(i *Input) { i.Comment = strings.Repeat("🧾", 2001) }, false},
		{"comment may not contain NUL", func(i *Input) { i.Comment = "Проверено\x00" }, false},
		{"public reason counts supplementary characters", func(i *Input) { i.PublicReason = strings.Repeat("🧾", 500) }, true},
		{"public reason exceeds code point limit", func(i *Input) { i.PublicReason = strings.Repeat("🧾", 501) }, false},
		{"public reason may not contain NUL", func(i *Input) { i.PublicReason = "Пояснение\x00" }, false},
		{"counter requires public reason", func(i *Input) { i.Outcome = "COUNTER" }, false},
		{"counter", func(i *Input) { i.Outcome = "COUNTER"; i.PublicReason = "Изменены условия" }, true},
		{"request info requires fields", func(i *Input) {
			i.Outcome = "REQUEST_INFO"
			i.Offer = nil
			i.InfoRequest = &InfoRequest{Message: "Дополните заявку"}
		}, false},
		{"request info", func(i *Input) {
			i.Outcome = "REQUEST_INFO"
			i.Offer = nil
			i.InfoRequest = &InfoRequest{Message: "Дополните заявку", RequiredDocumentTypes: []string{"BANK_STATEMENT"}}
		}, true},
		{"request info message exceeds limit", func(i *Input) {
			i.Outcome = "REQUEST_INFO"
			i.Offer = nil
			i.InfoRequest = &InfoRequest{Message: strings.Repeat("Ж", 1001), RequiredDocumentTypes: []string{"BANK_STATEMENT"}}
		}, false},
		{"request info message may not contain NUL", func(i *Input) {
			i.Outcome = "REQUEST_INFO"
			i.Offer = nil
			i.InfoRequest = &InfoRequest{Message: "Дополните\x00заявку", RequiredDocumentTypes: []string{"BANK_STATEMENT"}}
		}, false},
		{"v2 request", func(i *Input) {
			i.Outcome = "REQUEST_INFO"
			i.Offer = nil
			i.InfoRequest = &InfoRequest{Message: strings.Repeat("Ж", 1000), V2: true, RequirementIDs: []string{"id"}}
		}, true},
		{"v2 request message exceeds limit", func(i *Input) {
			i.Outcome = "REQUEST_INFO"
			i.Offer = nil
			i.InfoRequest = &InfoRequest{Message: strings.Repeat("Ж", 1001), V2: true, RequirementIDs: []string{"id"}}
		}, false},
		{"v2 mixed request", func(i *Input) {
			i.Outcome = "REQUEST_INFO"
			i.Offer = nil
			i.InfoRequest = &InfoRequest{Message: "Дополните заявку", V2: true, RequirementIDs: []string{"id"}, RequiredFields: []string{"COMPANY_REVENUE_12M"}}
		}, false},
		{"reject requires reason", func(i *Input) { i.Outcome = "REJECT"; i.Offer = nil }, false},
		{"reject", func(i *Input) {
			i.Outcome = "REJECT"
			i.Offer = nil
			i.PublicReason = "Не соответствует условиям"
		}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := base
			tt.change(&in)
			err := Validate(in)
			if tt.valid && err != nil || !tt.valid && !errors.Is(err, ErrValidation) {
				t.Fatalf("validation error = %v, valid = %v", err, tt.valid)
			}
		})
	}
}

type decisionRepositoryStub struct {
	input    Input
	preview  Preview
	ready    bool
	prepared bool
}

func (s *decisionRepositoryStub) PrepareDecision(_ context.Context, _ Input) (Preview, bool) {
	s.prepared = true
	return s.preview, s.ready
}

func (s *decisionRepositoryStub) Decide(_ context.Context, input Input) (model.Case, error) {
	s.input = input
	return model.Case{ID: input.CaseID, Version: input.ExpectedVersion + 1}, nil
}

type decisionTransactionStub struct{ active bool }

func (s *decisionTransactionStub) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	s.active = true
	defer func() { s.active = false }()
	return fn(ctx)
}

type explanationStub struct {
	outcome string
	inTx    *decisionTransactionStub
	result  bool
	err     error
}

func (s *explanationStub) Empathetic(_ context.Context, outcome string) (bool, error) {
	if s.inTx.active {
		return false, errors.New("assistant called inside transaction")
	}
	s.outcome = outcome
	return s.result, s.err
}

func TestExecuteControlsPublicReasonAndDecisionStyle(t *testing.T) {
	for _, tc := range []struct {
		outcome            string
		ready, style, want bool
		err                error
	}{
		{"COUNTER", true, true, false, nil},
		{"REJECT", true, true, true, nil},
		{"REJECT", true, true, false, errors.New("unavailable")},
		{"REJECT", false, true, false, nil},
	} {
		repo := &decisionRepositoryStub{ready: tc.ready}
		tx := &decisionTransactionStub{}
		assistant := &explanationStub{inTx: tx, result: tc.style, err: tc.err}
		input := Input{CaseID: uuid.New(), AnalystID: uuid.New(), IdempotencyKey: uuid.New(), ExpectedVersion: 1, Outcome: tc.outcome, Comment: "Внутренний комментарий", PublicReason: "Предлагаем другие условия."}
		if input.Outcome == "COUNTER" {
			input.Offer = &Offer{ProductID: uuid.New(), AmountKopecks: 100000000, TermMonths: 12, RateBPS: 1600}
		}
		if _, err := New(repo, tx, assistant).Execute(t.Context(), input); err != nil {
			t.Fatal(err)
		}
		if !repo.input.RenderExplanation || repo.input.Empathetic != tc.want || (assistant.outcome != "") != tc.ready {
			t.Fatal("incorrect style or route")
		}
		text := Explanation(repo.input, "Гибкий кредит")
		if !strings.Contains(text, input.PublicReason) || strings.Contains(text, input.Comment) || strings.Contains(text, "К сожалению") != tc.want {
			t.Fatal(text)
		}
		if input.Outcome == "COUNTER" && (!strings.Contains(text, "Гибкий кредит") || !strings.Contains(text, "16,00%") || !strings.Contains(text, "1000000,00 ₽")) {
			t.Fatal(text)
		}
	}
}

func TestExecuteApproveHasTextWithoutAssistant(t *testing.T) {
	repo := &decisionRepositoryStub{}
	tx := &decisionTransactionStub{}
	input := Input{
		CaseID: uuid.New(), AnalystID: uuid.New(), IdempotencyKey: uuid.New(), ExpectedVersion: 1,
		Outcome: "APPROVE", Comment: "Внутренний комментарий",
		Offer: &Offer{ProductID: uuid.New(), AmountKopecks: 100000000, TermMonths: 12, RateBPS: 1600},
	}
	got, err := New(repo, tx, nil).Execute(context.Background(), input)
	if err != nil || got.ID != input.CaseID || got.Version != input.ExpectedVersion+1 {
		t.Fatalf("case = %+v, err = %v", got, err)
	}
	if repo.prepared || !repo.input.RenderExplanation || !strings.Contains(Explanation(repo.input, ""), "решение об одобрении") {
		t.Fatalf("prepared=%t client text=%q", repo.prepared, repo.input.ClientText)
	}
}
