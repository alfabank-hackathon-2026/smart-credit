package application

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	httpapi "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http"
	infohandler "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/info"
	assessmenthandler "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/assessment"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	infousecase "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/info"
)

func TestLegacyDocumentReplyWithSavedPreferences(t *testing.T) {
	f := newApplicationFixture(t)
	if _, err := f.db.Exec(t.Context(), `UPDATE applications SET product_snapshot=jsonb_set(product_snapshot,'{required_document_types}','["BANK_STATEMENT"]') WHERE id=$1`, f.draft.ID); err != nil {
		t.Fatal(err)
	}
	f.submit(t, "BANK_STATEMENT")
	requestID := uuid.New()
	f.project(t, 1, &eventspb.ApplicationPublicStatePublished{
		Status: eventspb.ClientStatus_CLIENT_STATUS_NEEDS_INFO, StageLabel: "Additional information",
		ActiveInfoRequest: &commonpb.InfoRequest{
			RequestId: requestID.String(), CreatedAt: timestamppb.Now(), Message: "Please attach a business plan",
			RequiredDocumentTypes: []commonpb.DocumentType{commonpb.DocumentType_DOCUMENT_TYPE_BUSINESS_PLAN},
		},
	})
	app, err := f.repo.Get(t.Context(), f.params.OrgID, f.draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	router := httpapi.New(httpapi.Params{
		Verifier:   assessmentPrincipal{model.Principal{OrgID: f.params.OrgID, UserID: f.params.UserID, Role: "CLIENT"}},
		Assessment: assessmenthandler.New(f.db, ""), ApplicationInfo: infohandler.New(infousecase.New(f.repo)),
	})
	path := "/client/applications/" + app.ID.String()
	invoke := func(request *http.Request, expected int) string {
		t.Helper()
		request.Header.Set("Authorization", "Bearer synthetic")
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != expected {
			t.Fatalf("%s %s: got %d, want %d: %s", request.Method, request.URL.Path, response.Code, expected, response.Body.String())
		}
		return response.Body.String()
	}
	prefs := httptest.NewRequest(http.MethodPut, path+"/assessment-input", strings.NewReader(`{"schema_version":1,"preferences":{"max_payment_kopecks":1000,"minimum_useful_amount_kopecks":5000}}`))
	prefs.Header.Set("If-Match", fmt.Sprintf(`"%d"`, app.Version))
	invoke(prefs, http.StatusOK)
	key := uuid.NewString()
	reply := func(expected int) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path+"/info", strings.NewReader(fmt.Sprintf(`{"request_id":%q}`, requestID)))
		req.Header.Set("Idempotency-Key", key)
		return invoke(req, expected)
	}
	reply(http.StatusUnprocessableEntity)
	plan, err := f.repo.AddDocument(t.Context(), model.AddApplicationDocumentParams{
		OrgID: f.params.OrgID, UserID: f.params.UserID, ApplicationID: app.ID, IdempotencyKey: uuid.New(),
		DocumentType: "BUSINESS_PLAN", FileName: "plan.txt", Content: []byte("business plan"),
	})
	if err != nil {
		t.Fatal(err)
	}
	accepted := reply(http.StatusAccepted)
	if replay := reply(http.StatusAccepted); replay != accepted {
		t.Fatal("replaying the answer changed its receipt")
	}
	var events int
	if err := f.db.QueryRow(t.Context(), `SELECT count(*) FROM outbox WHERE aggregate_id=$1 AND event_type='InfoProvided'`, app.ID).Scan(&events); err != nil || events != 1 {
		t.Fatalf("InfoProvided events = %d, err = %v", events, err)
	}
	info := f.event(t, "InfoProvided").GetInfoProvided()
	if len(info.Documents) != 2 || info.Documents[0].DocumentId != app.Documents[0].ID.String() || info.Documents[1].DocumentId != plan.ID.String() {
		t.Fatal("reply lost the original bank statement or the requested business plan")
	}
	var sub assessment.Submission
	if err := json.Unmarshal(info.AssessmentInputJson, &sub); err != nil {
		t.Fatal(err)
	}
	if p := sub.Preferences; p.MaxPaymentKopecks == nil || *p.MaxPaymentKopecks != 1000 || p.MinimumUsefulAmountKopecks == nil || *p.MinimumUsefulAmountKopecks != 5000 {
		t.Fatal("reply lost the saved loan preferences")
	}
}
