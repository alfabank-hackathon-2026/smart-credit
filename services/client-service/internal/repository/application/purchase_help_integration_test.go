package application

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistanthelp"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	assessmenthandler "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/assessment"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/middleware"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

func TestPurchaseNeedsReachAuthoritativeHelpAndSubmission(t *testing.T) {
	f := newApplicationFixture(t)
	handler := func(org uuid.UUID) http.Handler {
		return middleware.RequireClient(assessmentPrincipal{model.Principal{OrgID: org, UserID: f.params.UserID, Role: "CLIENT"}}, assessmenthandler.New(f.db, "", f.repo.GetHelp).Wrap(http.NotFoundHandler()))
	}
	perform := func(org uuid.UUID, method, path, body string, version int64) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/client/applications/"+f.draft.ID.String()+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer synthetic")
		req.Header.Set("If-Match", fmt.Sprintf(`"%d"`, version))
		w := httptest.NewRecorder()
		handler(org).ServeHTTP(w, req)
		return w
	}
	total, first, own := int64(500000000), int64(280000000), int64(0)
	input := assessment.Submission{SchemaVersion: 1, Preferences: assessment.Preferences{PurchaseNeed: &assessment.PurchaseNeed{TotalKopecks: total, RequiredNowKopecks: &first, OwnFundsKopecks: &own, Mode: "STAGED", Confirmed: true}}}
	body, _ := json.Marshal(input)
	w := perform(f.params.OrgID, http.MethodPut, "/assessment-input", string(body), f.draft.Version)
	if w.Code != 200 {
		t.Fatalf("save=%d %s", w.Code, w.Body.String())
	}
	var saved struct {
		Version int64
		Input   assessment.Submission `json:"assessment_input"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Input.Preferences.PurchaseNeed == nil || !saved.Input.Preferences.PurchaseNeed.Confirmed {
		t.Fatal("confirmed needs were not persisted")
	}
	if stale := perform(f.params.OrgID, http.MethodPut, "/assessment-input", string(body), f.draft.Version); stale.Code != 409 {
		t.Fatalf("stale overwrite=%d", stale.Code)
	}
	if foreign := perform(uuid.New(), http.MethodGet, "/help", "", 0); foreign.Code != 404 {
		t.Fatalf("foreign context=%d", foreign.Code)
	}
	readHelp := func() *pb.HelpContext {
		t.Helper()
		reply := perform(f.params.OrgID, http.MethodGet, "/help?projection=metadata", "", 0)
		if reply.Code != 200 {
			t.Fatalf("help=%d %s", reply.Code, reply.Body.String())
		}
		c := new(pb.HelpContext)
		if err := protojson.Unmarshal(reply.Body.Bytes(), c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	staged := readHelp()
	if staged.GetInterfaceContext() != nil || len(staged.Statements) != 0 || len(staged.Evidence) != 0 || len(staged.Targets) != 0 {
		t.Fatal("GET exposed case facts")
	}
	text := func(c *pb.HelpContext) string {
		input := map[string]any{"context_id": c.ContextId, "source_revision": c.SourceRevision, "catalog_version": c.CatalogVersion, "mode": "ASSESSMENT", "detail": "CONCISE", "target_ids": []string{"purchase-need"}}
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		reply := perform(f.params.OrgID, http.MethodPost, "/help", string(raw), 0)
		if reply.Code != 200 {
			t.Fatalf("purchase projection: %d %s", reply.Code, reply.Body)
		}
		return reply.Body.String()
	}
	if !strings.Contains(text(staged), "закупка по этапам подтверждена") {
		t.Fatal("staged need absent from authoritative context")
	}
	input.Preferences.PurchaseNeed.Mode = "ALL_NOW"
	input.Preferences.PurchaseNeed.RequiredNowKopecks = &total
	body, _ = json.Marshal(input)
	w = perform(f.params.OrgID, http.MethodPut, "/assessment-input", string(body), saved.Version)
	if w.Code != 200 {
		t.Fatalf("changed need=%d %s", w.Code, w.Body.String())
	}
	allNow := readHelp()
	if allNow.ContextId == staged.ContextId || !strings.Contains(text(allNow), "всё требуется одновременно") {
		t.Fatal("changed needs retained old context")
	}
	f.submit(t)
	var sent assessment.Submission
	if err := json.Unmarshal(f.event(t, "ApplicationSubmitted").GetApplicationSubmitted().AssessmentInputJson, &sent); err != nil {
		t.Fatal(err)
	}
	if sent.Preferences.PurchaseNeed == nil || sent.Preferences.PurchaseNeed.Mode != "ALL_NOW" || *sent.Preferences.PurchaseNeed.OwnFundsKopecks != 0 {
		t.Fatal("submission event lost confirmed needs or explicit zero")
	}
}

func TestChangedPurchaseNeedTravelsWithInfoReply(t *testing.T) {
	f := newApplicationFixture(t)
	f.submit(t)
	requestID := uuid.New()
	f.project(t, 1, &eventspb.ApplicationPublicStatePublished{Status: eventspb.ClientStatus_CLIENT_STATUS_NEEDS_INFO, StageLabel: "Нужны сведения", ActiveInfoRequest: &commonpb.InfoRequest{RequestId: requestID.String(), Message: "Уточните срок и потребность", CreatedAt: timestamppb.Now(), RequiredFields: []commonpb.InfoField{commonpb.InfoField_INFO_FIELD_APPLICATION_TERM_MONTHS}}})
	current, err := f.repo.Get(t.Context(), f.params.OrgID, f.draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	total, first, own := int64(500000000), int64(280000000), int64(0)
	input := assessment.Submission{SchemaVersion: 1, Preferences: assessment.Preferences{PurchaseNeed: &assessment.PurchaseNeed{TotalKopecks: total, RequiredNowKopecks: &first, OwnFundsKopecks: &own, Mode: "STAGED", Confirmed: true}}}
	body, _ := json.Marshal(input)
	req := httptest.NewRequest(http.MethodPut, "/client/applications/"+f.draft.ID.String()+"/assessment-input", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer synthetic")
	req.Header.Set("If-Match", fmt.Sprintf(`"%d"`, current.Version))
	w := httptest.NewRecorder()
	middleware.RequireClient(assessmentPrincipal{model.Principal{OrgID: f.params.OrgID, UserID: f.params.UserID, Role: "CLIENT"}}, assessmenthandler.New(f.db, "", f.repo.GetHelp).Wrap(http.NotFoundHandler())).ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("save during NEEDS_INFO=%d %s", w.Code, w.Body.String())
	}
	term := 12
	requestHash := sha256.Sum256([]byte("synthetic-changed-purchase"))
	_, err = f.repo.ProvideInfo(t.Context(), model.ProvideInfoParams{OrgID: f.params.OrgID, UserID: f.params.UserID, ApplicationID: f.draft.ID, RequestID: requestID, IdempotencyID: uuid.New(), Fields: &model.ApplicationPatch{TermMonths: &term}, RequestHash: requestHash[:]})
	if err != nil {
		t.Fatal(err)
	}
	var sent assessment.Submission
	if err = json.Unmarshal(f.event(t, "InfoProvided").GetInfoProvided().AssessmentInputJson, &sent); err != nil {
		t.Fatal(err)
	}
	if sent.Preferences.PurchaseNeed == nil || !sent.Preferences.PurchaseNeed.Confirmed || sent.Preferences.PurchaseNeed.Mode != "STAGED" || *sent.Preferences.PurchaseNeed.RequiredNowKopecks != first {
		t.Fatal("info reply lost changed confirmed purchase need")
	}
}

func TestClientAssessmentFactorsPostgres(t *testing.T) {
	f := newApplicationFixture(t)
	_, err := f.db.Exec(t.Context(), `UPDATE applications SET public_assessment=jsonb_build_object(
		'assessment_id','assessment-one','valid_until',now()+interval '1 hour',
		'financial','{"period_from":"2025-01","period_to":"2025-12","operating_margin_bps":8800}'::jsonb,
		'candidates','[{"candidate_id":"summer","product_name":"Сезонный расчёт","schedule":{"amount_kopecks":802000000}}]'::jsonb,
		'changes','[{"path":"status","previous":"PENDING","current":"CURRENT"}]'::jsonb),
		assessment_input='{"preferences":{"purchase_need":{"mode":"STAGED","total_kopecks":900000000}}}' WHERE id=$1`, f.draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	h := middleware.RequireClient(assessmentPrincipal{model.Principal{OrgID: f.params.OrgID, UserID: f.params.UserID, Role: "CLIENT"}}, assessmenthandler.New(f.db, "", f.repo.GetHelp).Wrap(http.NotFoundHandler()))
	path := "/client/applications/" + f.draft.ID.String() + "/help"
	request := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer synthetic")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %d %s", method, w.Code, w.Body)
		}
		return w
	}
	w := request(http.MethodGet, path+"?projection=metadata", "")
	var metadata pb.HelpContext
	if err := protojson.Unmarshal(w.Body.Bytes(), &metadata); err != nil {
		t.Fatal(err)
	}
	in := assistanthelp.SelectionRequest{ContextID: metadata.ContextId, SourceRevision: metadata.SourceRevision, CatalogVersion: metadata.CatalogVersion, Mode: "QUESTION", Detail: "CONCISE", Question: "Какие факторы повлияли на оценку моей заявки?"}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	w = request(http.MethodPost, path, string(raw))
	var answer pb.HelpResponse
	if err := protojson.Unmarshal(w.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.GetStatus() != pb.AnswerStatus_ANSWER_STATUS_ANSWERED || !strings.Contains(w.Body.String(), "2025-01") || strings.Contains(w.Body.String(), "Сезонный расчёт") || strings.Contains(w.Body.String(), "purchase-need") {
		t.Fatalf("wrong assessment facts: %s", w.Body)
	}
	for _, action := range answer.GetActions() {
		if action.Kind != pb.ActionKind_ACTION_KIND_OPEN_FACTOR || action.TargetId != "cashflow" {
			t.Fatal("unrelated navigation", action)
		}
	}
}
