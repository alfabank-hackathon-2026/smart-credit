package assistanthelp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

func TestWorkflowHTTPReturnsOneCurrentStep(t *testing.T) {
	const client = pb.Audience_AUDIENCE_CLIENT
	const analyst = pb.Audience_AUDIENCE_ANALYST
	now := time.Now().UTC()
	blocker := &DraftBlocker{"field:term", "Срок кредита", "Укажите срок кредита в месяцах."}
	for _, tc := range []struct {
		name, status     string
		role             pb.Audience
		commands         []string
		change           func(*View)
		target, contains string
	}{
		{"partial draft", "DRAFT", client, []string{"EDIT_DRAFT", "SUBMIT"}, func(v *View) { v.DraftBlocker = blocker }, "field:term", "срок кредита"},
		{"ready draft", "DRAFT", client, []string{"EDIT_DRAFT", "SUBMIT"}, nil, "submit", "подтвердите отправку"},
		{"no submission permission", "DRAFT", client, []string{"EDIT_DRAFT"}, nil, "", "правом подачи"},
		{"pending beats edit", "DRAFT", client, nil, func(v *View) { v.Pending = true; v.DraftBlocker = blocker }, "application", "последнего действия"},
		{"single open request", "NEEDS_INFO", client, []string{"PROVIDE_INFO"}, func(v *View) {
			v.ActiveRequestIDs = []string{"request"}
			v.Requirements = []Requirement{{ID: "first", Label: "Отчёт", Provided: true}, {ID: "second", Label: "Выписка"}}
		}, "requirement:second", "Выписка"},
		{"bank processing", "UNDER_REVIEW", client, nil, nil, "timeline", "на рассмотрении"},
		{"expired assessment", "UNDER_REVIEW", client, nil, func(v *View) { v.Public = &assessment.PublicResult{ValidUntil: now.Add(-time.Hour)} }, "timeline", "на рассмотрении"},
		{"active offer", "OFFER_AVAILABLE", client, []string{"ACCEPT_OFFER"}, func(v *View) { v.Offer = &pb.OfferContext{Id: "offer", ExpiresAt: timestamppb.New(now.Add(time.Hour))} }, "offer", "сверьте"},
		{"expired offer", "OFFER_AVAILABLE", client, []string{"ACCEPT_OFFER"}, func(v *View) {
			v.Offer = &pb.OfferContext{Id: "offer", ExpiresAt: timestamppb.New(now.Add(-time.Hour))}
		}, "timeline", "нет действующего предложения"},
		{"sign", "FORMALIZING", client, []string{"SIGN"}, func(v *View) { v.Offer = &pb.OfferContext{Id: "signed-contract"} }, "signature", "подписанию"},
		{"offer unavailable to viewer", "OFFER_AVAILABLE", client, nil, func(v *View) { v.Offer = &pb.OfferContext{Id: "offer", ExpiresAt: timestamppb.New(now.Add(time.Hour))} }, "timeline", "истории"},
		{"no contract to sign", "FORMALIZING", client, []string{"SIGN"}, nil, "timeline", "идёт оформление"},
		{"read-only incomplete draft", "DRAFT", client, []string{"SUBMIT"}, func(v *View) { v.DraftBlocker = blocker }, "", "правом редактирования"},
		{"draft upload unavailable", "DRAFT", client, []string{"EDIT_DRAFT", "SUBMIT"}, func(v *View) {
			v.DraftBlocker = &DraftBlocker{Target: "requirement:cash", Label: "Выписка", Text: "Приложите выписку."}
		}, "", "правом загрузки"},
		{"signed", "FORMALIZING", client, nil, nil, "timeline", "идёт оформление"},
		{"unassigned case", statusManualReview, analyst, []string{"VIEW", "TAKE"}, nil, "take", "Возьмите дело"},
		{"assigned to me", statusManualReview, analyst, []string{"VIEW", "DECIDE"}, nil, "assessment", "Проверьте оценку"},
		{"assigned elsewhere", statusManualReview, analyst, []string{"VIEW"}, nil, "timeline", "назначенный аналитик"},
		{"existing request", statusNeedsInfo, analyst, []string{"VIEW"}, func(v *View) { v.ActiveRequestIDs = []string{"request"} }, "requirements", "уже направлен"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			screen := "APPLICATION_DETAILS"
			if tc.role == analyst {
				screen = "ANALYST_CASE"
			}
			v := View{ApplicationID: "22222222-2222-4222-8222-222222222222", Revision: "1", Status: tc.status, Interface: CommandContext(screen, nil, tc.commands, false)}
			if tc.change != nil {
				tc.change(&v)
			}
			c := Context(v, tc.role, now)
			for _, mode := range []string{"NEXT_STEP", "QUESTION"} {
				input := SelectionRequest{ContextID: c.ContextId, SourceRevision: v.Revision, CatalogVersion: CatalogVersion, Mode: mode, Detail: "CONCISE"}
				if mode == "QUESTION" {
					input.Question = "Что мне делать дальше?"
				}
				body, err := json.Marshal(input)
				if err != nil {
					t.Fatal(err)
				}
				w := httptest.NewRecorder()
				ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/help", bytes.NewReader(body)), "", tc.role, allowTestRead, func(context.Context, HelpScope) (View, error) { return v, nil })
				var out pb.HelpResponse
				if w.Code != http.StatusOK {
					t.Fatalf("%s: %d %s", mode, w.Code, w.Body.String())
				}
				if err = protojson.Unmarshal(w.Body.Bytes(), &out); err != nil {
					t.Fatal(err)
				}
				if len(out.Blocks) != 1 || len(out.Blocks[0].Items) != 1 || !strings.Contains(out.Blocks[0].Items[0].Text, tc.contains) || out.FallbackReason != pb.FallbackReason_FALLBACK_REASON_NONE {
					t.Fatalf("%s: unexpected navigation answer: %v", mode, &out)
				}
				if tc.target == "" {
					if len(out.Actions) != 0 {
						t.Fatalf("unexpected action %v", out.Actions)
					}
				} else if len(out.Actions) != 1 || out.Actions[0].TargetId != tc.target {
					t.Fatalf("%s: expected target %s, got %v", mode, tc.target, out.Actions)
				}
			}
		})
	}
}
