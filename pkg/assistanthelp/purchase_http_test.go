package assistanthelp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc"

	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

type purchaseClassifier struct {
	pb.UnimplementedAssistantHelpServiceServer
	calls    atomic.Int32
	classify func(*pb.GuideRequest) *pb.GuideResponse
}

func (c *purchaseClassifier) Guide(_ context.Context, req *pb.GuideRequest) (*pb.GuideResponse, error) {
	c.calls.Add(1)
	return c.classify(req), nil
}

func startPurchaseClassifier(t *testing.T, c *purchaseClassifier) string {
	t.Helper()
	listener, target := listenAssistantTest(t)
	server := grpc.NewServer()
	pb.RegisterAssistantHelpServiceServer(server, c)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	return target
}

func purchaseHTTP(t *testing.T, target string, input PurchaseRequest, load func(context.Context) (ClientOffer, error)) *httptest.ResponseRecorder {
	t.Helper()
	payload, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	ServePurchase(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(payload)), target, allowTestRead, load)
	return rec
}

func TestPurchaseHTTPSharedDescriptions(t *testing.T) {
	raw, err := os.ReadFile("testdata/purchase-descriptions.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Description string
		Total, Now  *int64
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	offer := ClientOffer{ID: "11111111-1111-4111-8111-111111111111", Version: 1, ExpiresAt: time.Now().Add(time.Hour)}
	load := func(ctx context.Context) (ClientOffer, error) { return offer, ctx.Err() }
	classifier := &purchaseClassifier{classify: func(*pb.GuideRequest) *pb.GuideResponse { return &pb.GuideResponse{} }}
	target := startPurchaseClassifier(t, classifier)
	for _, tc := range cases {
		t.Run(tc.Description, func(t *testing.T) {
			input := PurchaseRequest{Version: 1, OfferID: offer.ID, Description: tc.Description}
			rec := purchaseHTTP(t, target, input, load)
			if tc.Description == "" || utf8.RuneCountInString(tc.Description) > 600 {
				if rec.Code != 400 {
					t.Fatalf("expected invalid request: %d", rec.Code)
				}
				return
			}
			var actual struct {
				Suggestion PurchaseSuggestion
				Source     string
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &actual); err != nil {
				t.Fatal(err)
			}
			want := PurchaseSuggestion{Total: tc.Total, RequiredNow: tc.Now}
			if rec.Code != 200 || actual.Source != sourceRules || !reflect.DeepEqual(actual.Suggestion, want) {
				t.Fatalf("unexpected HTTP result %d: %s", rec.Code, rec.Body)
			}
		})
	}
	if calls := classifier.calls.Load(); calls != 0 {
		t.Fatalf("expected deterministic branches, classifier calls %d", calls)
	}
}

func TestPurchaseHTTPClassifierReceivesOnlyLocalItemLabel(t *testing.T) {
	offer := ClientOffer{ID: "11111111-1111-4111-8111-111111111111", Version: 1, ExpiresAt: time.Now().Add(time.Hour)}
	load := func(ctx context.Context) (ClientOffer, error) { return offer, ctx.Err() }
	total := int64(250_000_000)
	for _, tc := range []struct {
		name     string
		response *pb.GuideResponse
		accepted bool
	}{
		{"item label", &pb.GuideResponse{ModelVersion: "qwen2.5:7b", Result: &pb.GuideResponse_PurchaseLabels{PurchaseLabels: &pb.PurchaseLabels{Roles: []pb.PurchaseItemRole{pb.PurchaseItemRole_PURCHASE_ITEM_ROLE_ITEM}}}}, true},
		{"no selection", &pb.GuideResponse{ModelVersion: "qwen2.5:7b", Result: &pb.GuideResponse_PurchaseLabels{PurchaseLabels: &pb.PurchaseLabels{Roles: []pb.PurchaseItemRole{pb.PurchaseItemRole_PURCHASE_ITEM_ROLE_UNKNOWN}}}}, false},
		{"old scalar contract", &pb.GuideResponse{ModelVersion: "qwen2.5:7b", Result: &pb.GuideResponse_Purchase{Purchase: &pb.PurchaseDraft{TotalKopecks: &total}}}, false},
		{"wrong count", &pb.GuideResponse{ModelVersion: "qwen2.5:7b", Result: &pb.GuideResponse_PurchaseLabels{PurchaseLabels: &pb.PurchaseLabels{Roles: []pb.PurchaseItemRole{1, 1}}}}, false},
		{"unknown role", &pb.GuideResponse{ModelVersion: "qwen2.5:7b", Result: &pb.GuideResponse_PurchaseLabels{PurchaseLabels: &pb.PurchaseLabels{Roles: []pb.PurchaseItemRole{999}}}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &purchaseClassifier{classify: func(req *pb.GuideRequest) *pb.GuideResponse {
				if !reflect.DeepEqual(req.GetPurchaseFragments().GetItems(), []string{"короба"}) {
					t.Errorf("unexpected classification request %v", req)
				}
				return tc.response
			}}
			rec := purchaseHTTP(t, startPurchaseClassifier(t, c), PurchaseRequest{Version: 1, OfferID: offer.ID, Description: "Купить станок за 2 млн ₽ и короба за 500 тыс. ₽."}, load)
			var actual struct {
				Suggestion PurchaseSuggestion
				Source     string
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &actual); err != nil {
				t.Fatal(err)
			}
			if rec.Code != 200 || c.calls.Load() != 1 || actual.Suggestion.RequiredNow != nil {
				t.Fatalf("unexpected response: %s", rec.Body)
			}
			if tc.accepted {
				if actual.Source != "model" || actual.Suggestion.Total == nil || *actual.Suggestion.Total != total {
					t.Fatalf("expected grounded selection: %s", rec.Body)
				}
			} else if actual.Source != sourceRules || actual.Suggestion.Total != nil {
				t.Fatalf("unexpected prefill: %s", rec.Body)
			}
		})
	}
}

func TestPurchaseHTTPConfirmedBudgetRechecksOffer(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	offer := ClientOffer{ID: id, Version: 1, Amount: 10000, ExpiresAt: time.Now().Add(time.Hour)}
	loads := 0
	rec := purchaseHTTP(t, "", PurchaseRequest{Version: 1, OfferID: id, Budget: &CoverageInput{Total: 10000, RequiredNow: 5000}}, func(context.Context) (ClientOffer, error) {
		loads++
		if loads == 2 {
			offer.Version++
		}
		return offer, nil
	})
	if loads != 2 || rec.Code != http.StatusConflict {
		t.Fatalf("loads %d code %d", loads, rec.Code)
	}
}

func TestPurchaseHTTPFinancialFiguresKeepTheirOwnScope(t *testing.T) {
	offer := ClientOffer{ID: "11111111-1111-4111-8111-111111111111", Version: 1, ExpiresAt: time.Now().Add(time.Hour)}
	for _, description := range []string{
		"Бюджет закупки 5 млн ₽. Выручка сейчас 2 млн ₽.",
		"Бюджет закупки 5 млн ₽. На счете сейчас 2 млн ₽.",
		"Бюджет закупки 5 млн ₽. Перечисление при заказе 2 млн ₽.",
		"Бюджет закупки 5 млн ₽. Касса сейчас 2 млн ₽.",
	} {
		rec := purchaseHTTP(t, "", PurchaseRequest{Version: 1, OfferID: offer.ID, Description: description}, func(context.Context) (ClientOffer, error) { return offer, nil })
		var response struct {
			Suggestion PurchaseSuggestion
			Source     string
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if rec.Code != 200 || response.Source != sourceRules || response.Suggestion.Total == nil || *response.Suggestion.Total != 500000000 || response.Suggestion.RequiredNow != nil {
			t.Fatalf("%s => %s", description, rec.Body)
		}
	}
}
