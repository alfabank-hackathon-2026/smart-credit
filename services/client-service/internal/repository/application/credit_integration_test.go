package application

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/consumer/bankevents"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/generated"
	httpapi "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http"
	gethandler "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/get"
	infohandler "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/info"
	updatehandler "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/update"
	producthandler "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/product"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	productrepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/product"
	getusecase "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/get"
	infousecase "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/info"
	updateusecase "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/update"
)

func TestCreditRequestAndBankProjectionIntegration(t *testing.T) {
	f := newApplicationFixture(t)
	projectCreditProduct(t, f)
	f.params.IdempotencyID = uuid.New()
	var err error
	f.draft, err = f.repo.Create(t.Context(), f.params)
	if err != nil {
		t.Fatal(err)
	}

	guarantee := addSecurityDocument(t, f, "GUARANTEE_AGREEMENT")
	collateral := addSecurityDocument(t, f, "COLLATERAL_DOCUMENT")
	w := creditHTTP(t, f, http.MethodGet, "", "", 200)
	var draft generated.ClientApplication
	if err := json.Unmarshal(w.Body.Bytes(), &draft); err != nil {
		t.Fatal(err)
	}
	tag := fmt.Sprintf("%q", fmt.Sprint(draft.Version))
	request := fmt.Sprintf(`{"financing_mode":"NON_REVOLVING_LINE","securities":[{"kind":"GUARANTEE","provider_name":"Поручитель","description":"Договор","document_ids":[%q]},{"kind":"COLLATERAL","provider_name":"Заёмщик","description":"Оборудование","document_ids":[%q]}]}`, guarantee.ID, collateral.ID)
	foreign := strings.Replace(request, guarantee.ID.String(), uuid.NewString(), 1)
	creditHTTP(t, f, http.MethodPatch, `{"credit_request":`+foreign+`}`, tag, 422)
	creditHTTP(t, f, http.MethodPatch, `{"credit_request":{"financing_mode":"SINGLE","securities":[]}}`, tag, 422)
	creditHTTP(t, f, http.MethodPatch, `{"credit_request":`+request+`}`, tag, 200)
	f.submit(t)
	sent := f.event(t, "ApplicationSubmitted").GetApplicationSubmitted().GetForm().GetCreditRequest()
	if sent.GetFinancingMode() != commonpb.FinancingMode_FINANCING_MODE_NON_REVOLVING_LINE ||
		len(sent.GetSecurities()) != 2 || sent.GetSecurities()[0].GetDocumentIds()[0] != guarantee.ID.String() {
		t.Fatalf("submitted credit request = %v", sent)
	}

	requestID := uuid.NewString()
	f.project(t, 1, &eventspb.ApplicationPublicStatePublished{
		Status: eventspb.ClientStatus_CLIENT_STATUS_NEEDS_INFO, StageLabel: "Нужны сведения",
		ActiveInfoRequest: &commonpb.InfoRequest{
			RequestId: requestID, Message: "Пришлите сведения о залоге", CreatedAt: timestamppb.Now(),
			RequiredDocumentTypes: []commonpb.DocumentType{commonpb.DocumentType_DOCUMENT_TYPE_COLLATERAL_DOCUMENT},
		},
	})
	revised := strings.Replace(request, "Оборудование", "Новое оборудование", 1)
	info := fmt.Sprintf(`{"request_id":%q,"fields":{"credit_request":%s},"document_ids":[]}`, requestID, revised)
	creditHTTP(t, f, http.MethodPost, info, "", 202)
	response := f.event(t, "InfoProvided").GetInfoProvided()
	if got := response.GetForm().GetCreditRequest().GetSecurities(); len(got) != 2 || got[1].GetDescription() != "Новое оборудование" || len(response.GetDocuments()) != 2 {
		t.Fatalf("info snapshot = %v", response)
	}

	assertCreditProjection(t, f, guarantee.ID)
}

func projectCreditProduct(t *testing.T, f applicationFixture) {
	t.Helper()
	event := &eventspb.Event{
		EventId: uuid.NewString(), AggregateType: "CATALOG", AggregateId: "catalog", AggregateVersion: 1,
		CorrelationId: uuid.NewString(), OccurredAt: timestamppb.Now(),
		Payload: &eventspb.Event_ProductCatalogPublished{ProductCatalogPublished: &eventspb.ProductCatalogPublished{
			Products: []*commonpb.Product{{
				ProductId: f.params.ProductID.String(), Code: "CREDIT", Name: "Демо", Version: 2,
				MinAmount:     &commonpb.Money{AmountKopecks: 100, Currency: "RUB"},
				MaxAmount:     &commonpb.Money{AmountKopecks: 100000000, Currency: "RUB"},
				MinTermMonths: 1, MaxTermMonths: 36,
				PurposeTags:    []commonpb.PurposeTag{commonpb.PurposeTag_PURPOSE_TAG_WORKING_CAPITAL},
				FinancingModes: []commonpb.FinancingMode{commonpb.FinancingMode_FINANCING_MODE_NON_REVOLVING_LINE},
				SecurityKinds:  []commonpb.SecurityKind{commonpb.SecurityKind_SECURITY_KIND_GUARANTEE, commonpb.SecurityKind_SECURITY_KIND_COLLATERAL},
				RequiredDocumentTypes: []commonpb.DocumentType{
					commonpb.DocumentType_DOCUMENT_TYPE_BANK_STATEMENT, commonpb.DocumentType_DOCUMENT_TYPE_BUSINESS_PLAN,
					commonpb.DocumentType_DOCUMENT_TYPE_GUARANTEE_AGREEMENT, commonpb.DocumentType_DOCUMENT_TYPE_COLLATERAL_DOCUMENT,
				},
			}},
		}},
	}
	if applied, err := bankevents.NewProjection(f.db).Execute(t.Context(), event); err != nil || !applied {
		t.Fatalf("project catalog: applied=%v, err=%v", applied, err)
	}
	repo := productrepo.New(f.db)
	list, err := repo.List(t.Context(), nil)
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("catalog: %+v, %v", list, err)
	}
	first := producthandler.ToAPI(list.Items[0])
	if first.FinancingModes == nil || len(*first.FinancingModes) != 1 || (*first.FinancingModes)[0] != common.NONREVOLVINGLINE || first.SecurityKinds == nil || len(*first.SecurityKinds) != 2 {
		t.Fatalf("catalog credit terms: %+v", first)
	}
}

func addSecurityDocument(t *testing.T, f applicationFixture, documentType string) model.ApplicationDocument {
	t.Helper()
	doc, err := f.repo.AddDocument(t.Context(), model.AddApplicationDocumentParams{
		OrgID: f.params.OrgID, UserID: f.params.UserID, ApplicationID: f.draft.ID,
		IdempotencyKey: uuid.New(), DocumentType: documentType, FileName: "demo.txt", Content: []byte("demo"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func assertCreditProjection(t *testing.T, f applicationFixture, documentID uuid.UUID) {
	t.Helper()
	loanID := uuid.NewString()
	deadline := "2027-02-28"
	offer := &commonpb.Offer{
		OfferId: uuid.NewString(), Kind: commonpb.OfferKind_OFFER_KIND_OFFER, ProductId: f.params.ProductID.String(),
		ProductVersion: 2, ProductName: "Демо", Amount: &commonpb.Money{AmountKopecks: 10000, Currency: "RUB"},
		TermMonths: 12, RateBps: 1000, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour)),
		CreditTerms: &commonpb.CreditTerms{
			FinancingMode: commonpb.FinancingMode_FINANCING_MODE_NON_REVOLVING_LINE, DrawdownDeadline: &deadline,
			RepaymentMethod:      commonpb.RepaymentMethod_REPAYMENT_METHOD_DIFFERENTIATED,
			InterestDayCount:     commonpb.InterestDayCount_INTEREST_DAY_COUNT_ACT_365_FIXED,
			SecurityRequirements: []*commonpb.SecurityRequirement{{Kind: commonpb.SecurityKind_SECURITY_KIND_GUARANTEE, Description: "Договор поручительства"}},
		},
	}
	security := &commonpb.SecurityItem{
		Id: uuid.NewString(), Kind: commonpb.SecurityKind_SECURITY_KIND_GUARANTEE, Status: commonpb.SecurityStatus_SECURITY_STATUS_PENDING,
		ProviderName: "Поручитель", Description: "Договор", DocumentIds: []string{documentID.String()},
	}
	f.project(t, 2, &eventspb.ApplicationPublicStatePublished{
		Status: eventspb.ClientStatus_CLIENT_STATUS_OFFER_AVAILABLE, StageLabel: "Оферта",
		ActiveOffer: offer, Securities: []*commonpb.SecurityItem{security},
	})
	offer.RateBps++
	changed := bankStateEvent(f.draft.ID, 3, &eventspb.ApplicationPublicStatePublished{
		Status: eventspb.ClientStatus_CLIENT_STATUS_FORMALIZING, StageLabel: "Оформление", ActiveOffer: offer,
	})
	if applied, err := bankevents.NewProjection(f.db).Execute(t.Context(), changed); err == nil || applied {
		t.Fatalf("changed terms for the same offer: applied=%v, err=%v", applied, err)
	}
	security.Status = commonpb.SecurityStatus_SECURITY_STATUS_VERIFIED
	f.project(t, 4, &eventspb.ApplicationPublicStatePublished{
		Status: eventspb.ClientStatus_CLIENT_STATUS_DISBURSED, StageLabel: "Выдано",
		LoanId: &loanID, Securities: []*commonpb.SecurityItem{security},
	})
	security.Status = commonpb.SecurityStatus_SECURITY_STATUS_REJECTED
	f.project(t, 3, &eventspb.ApplicationPublicStatePublished{
		Status: eventspb.ClientStatus_CLIENT_STATUS_FORMALIZING, StageLabel: "Устаревшее состояние",
		Securities: []*commonpb.SecurityItem{security},
	})
	w := creditHTTP(t, f, http.MethodGet, "", "", 200)
	var got generated.ClientApplication
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.LoanId == nil || got.LoanId.String() != loanID || got.Offer == nil || got.Offer.CreditTerms == nil ||
		got.Offer.CreditTerms.DrawdownDeadline == nil || got.Offer.CreditTerms.DrawdownDeadline.String() != deadline ||
		got.Securities == nil || len(*got.Securities) != 1 || (*got.Securities)[0].Status != common.SecurityItemStatusVERIFIED {
		t.Fatalf("public credit state = %s", w.Body.String())
	}
	if got.Form == nil || got.Form.CreditRequest == nil || got.Form.CreditRequest.Securities[1].Description != "Новое оборудование" {
		t.Fatalf("persisted credit request = %s", w.Body.String())
	}
}

func creditHTTP(t *testing.T, f applicationFixture, method, body, version string, want int) *httptest.ResponseRecorder {
	t.Helper()
	handler := httpapi.New(httpapi.Params{
		Verifier:          assessmentPrincipal{model.Principal{OrgID: f.params.OrgID, UserID: f.params.UserID, Role: "CLIENT"}},
		ApplicationGet:    gethandler.New(getusecase.New(f.repo)),
		ApplicationUpdate: updatehandler.New(updateusecase.New(f.repo)),
		ApplicationInfo:   infohandler.New(infousecase.New(f.repo)),
	})
	path := "/client/applications/" + f.draft.ID.String()
	if method == http.MethodPost {
		path += "/info"
	}
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer synthetic")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("If-Match", version)
	req.Header.Set("Idempotency-Key", uuid.NewString())
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != want {
		t.Fatalf("%s: status=%d, want=%d, body=%s", path, w.Code, want, w.Body.String())
	}
	return w
}
