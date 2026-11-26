package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistance"
	assistancehandler "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	applicationrepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/application"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage/storagetest"
	assistancerepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/testutil"
	useassistance "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/assistance"
)

const (
	needPath    = "/client/needs"
	requestPath = "/client/assistance-requests"
)

type assistanceVerifier struct {
	org, otherOrg, actor uuid.UUID
}

func (v assistanceVerifier) Verify(_ context.Context, token string) (model.Principal, error) {
	user := model.Principal{UserID: v.actor, OrgID: v.org, Role: "CLIENT"}
	switch token {
	case "other":
		user.OrgID = v.otherOrg
	case "agent":
		user.Role = "AGENT"
	}
	return user, nil
}

type assistanceFixture struct {
	db         *pgxpool.Pool
	org, actor uuid.UUID
	handler    http.Handler
}

func newAssistanceFixture(t *testing.T) assistanceFixture {
	t.Helper()
	db := testutil.Postgres(t)
	org, actor := uuid.New(), uuid.New()
	return assistanceFixture{db: db, org: org, actor: actor, handler: New(Params{
		Assistance: assistancehandler.New(useassistance.New(assistancerepo.New(db))),
		Verifier:   assistanceVerifier{org: org, otherOrg: uuid.New(), actor: actor},
	})}
}

func callAssistance(t *testing.T, handler http.Handler, method, path, body, token string, key uuid.UUID, version string, wantStatus int) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	if key != uuid.Nil {
		request.Header.Set("Idempotency-Key", key.String())
	}
	if version != "" {
		request.Header.Set("If-Match", version)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != wantStatus {
		t.Fatalf("%s %s: got %d, want %d: %s", method, path, recorder.Code, wantStatus, recorder.Body)
	}
	return recorder
}

func assistanceJSON[T any](t *testing.T, response *httptest.ResponseRecorder) T {
	t.Helper()
	var body T
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func TestCreditNeedAndAssistanceBeforeApplication(t *testing.T) {
	f := newAssistanceFixture(t)
	needKey := uuid.New()
	response := callAssistance(t, f.handler, "POST", needPath, "{}", "client", needKey, "", 201)
	need := assistanceJSON[api.Need](t, response)
	replay := callAssistance(t, f.handler, "POST", needPath, "{}", "client", needKey, "", 201)
	if need.NeedId == uuid.Nil || need.RequestedAmountKopecks != nil || response.Header().Get("ETag") != `"1"` ||
		response.Header().Get("Cache-Control") != "no-store" || replay.Body.String() != response.Body.String() {
		t.Fatalf("unexpected need or replay: %s", response.Body)
	}
	callAssistance(t, f.handler, "POST", needPath, `{"requested_term_months":12}`, "client", needKey, "", 409)
	body := fmt.Sprintf(`{"need_id":%q,"expected_need_version":1,"consent_version":3}`, need.NeedId)
	requestKey := uuid.New()
	callAssistance(t, f.handler, "POST", requestPath, body, "other", requestKey, "", 404)
	opened := callAssistance(t, f.handler, "POST", requestPath, body, "client", requestKey, "", 201)
	a := assistanceJSON[api.Assistance](t, opened)
	if a.Scope.ApplicationId != nil || a.Scope.NeedId != need.NeedId || a.OrgId != f.org || a.ConsentVersion != 3 {
		t.Fatalf("unexpected scope or consent: %s", opened.Body)
	}
	repeated := callAssistance(t, f.handler, "POST", requestPath, body, "client", requestKey, "", 201)
	if repeated.Body.String() != opened.Body.String() {
		t.Fatal("request replay changed the result")
	}
	callAssistance(t, f.handler, "POST", requestPath, body, "client", uuid.New(), "", 409)
	verifyCancellation(t, f, a.AssistanceId)
	var count int
	if err := f.db.QueryRow(t.Context(), "SELECT count(*) FROM applications").Scan(&count); err != nil || count != 0 {
		t.Fatalf("need created an application: %d, %v", count, err)
	}
}

func verifyCancellation(t *testing.T, f assistanceFixture, id uuid.UUID) {
	t.Helper()
	path := "/client/assistances/" + id.String()
	key := uuid.New()
	callAssistance(t, f.handler, "GET", path, "", "other", uuid.Nil, "", 404)
	callAssistance(t, f.handler, "GET", path, "", "agent", uuid.Nil, "", 403)
	callAssistance(t, f.handler, "GET", path, "", "client", uuid.Nil, "", 200)
	callAssistance(t, f.handler, "POST", path+"/cancel", "", "other", key, `"1"`, 404)
	callAssistance(t, f.handler, "POST", path+"/cancel", "", "client", key, `"2"`, 409)
	closed := callAssistance(t, f.handler, "POST", path+"/cancel", "", "client", key, `"1"`, 200)
	replay := callAssistance(t, f.handler, "POST", path+"/cancel", "", "client", key, `"1"`, 200)
	a := assistanceJSON[api.Assistance](t, closed)
	if a.Lifecycle != api.AssistanceLifecycleCLOSED || a.ClosedAt == nil || closed.Header().Get("ETag") != `"2"` ||
		replay.Body.String() != closed.Body.String() {
		t.Fatalf("unexpected cancellation or replay: %s", closed.Body)
	}
	event := readAssistanceEvent(t, f.db, id, 2)
	if event.GetAssistanceRequestCancelled().GetAssistance().GetCloseReason() != pb.CloseReason_CLOSE_REASON_CLIENT_CANCELLED {
		t.Fatalf("unexpected event: %v", event)
	}
}

func TestAssistanceFromDraftAndDeletion(t *testing.T) {
	f := newAssistanceFixture(t)
	draft, product := insertAssistanceDraft(t, f)
	body := fmt.Sprintf(`{"application_id":%q,"expected_application_version":2,"consent_version":1}`, draft)
	key := uuid.New()
	callAssistance(t, f.handler, "POST", requestPath, body, "other", key, "", 404)
	callAssistance(t, f.handler, "POST", requestPath, strings.Replace(body, "version\":2", "version\":1", 1), "client", key, "", 409)
	response := callAssistance(t, f.handler, "POST", requestPath, body, "client", key, "", 201)
	a := assistanceJSON[api.Assistance](t, response)
	if a.Scope.ApplicationId == nil || *a.Scope.ApplicationId != draft || a.Scope.NeedId == uuid.Nil {
		t.Fatalf("unexpected draft scope: %s", response.Body)
	}
	verifyDraftSnapshot(t, f.db, a.Scope.NeedId, draft, product)
	event := readAssistanceEvent(t, f.db, a.AssistanceId, 1)
	if event.GetAssistanceRequested().GetAssistance().GetScope().GetApplicationId() != draft.String() {
		t.Fatalf("unexpected opening event: %v", event)
	}
	repo := applicationrepo.New(applicationrepo.Adapt(f.db), storagetest.New(), "test-bucket")
	if err := repo.Delete(t.Context(), model.DeleteApplicationParams{OrgID: f.org, ApplicationID: draft, ExpectedVersion: 2}); err != nil {
		t.Fatal(err)
	}
	callAssistance(t, f.handler, "POST", requestPath, body, "client", key, "", 410)
	event = readAssistanceEvent(t, f.db, a.AssistanceId, 2)
	if event.GetAssistanceRequestCancelled().GetAssistance().GetCloseReason() != pb.CloseReason_CLOSE_REASON_DRAFT_DELETED {
		t.Fatalf("unexpected deletion event: %v", event)
	}
}

func insertAssistanceDraft(t *testing.T, f assistanceFixture) (uuid.UUID, uuid.UUID) {
	t.Helper()
	draft, product := uuid.New(), uuid.New()
	if _, err := f.db.Exec(t.Context(), `INSERT INTO companies
		(org_id,inn,name,okved,registered_at,revenue_12m_kopecks,profit_12m_kopecks,obligations_kopecks)
		VALUES ($1,'1234567890','Тестовая компания','62.01',now(),0,0,0)`, f.org); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(t.Context(), `INSERT INTO applications
		(id,org_id,client_user_id,product_id,product_version,product_snapshot,company_snapshot,
		version,requested_amount_kopecks,purpose_tag,purpose_description,assessment_input)
		VALUES ($1,$2,$3,$4,1,'{}','{}',2,123456,'OTHER','Цель',
		'{"schema_version":1,"preferences":{"max_payment_kopecks":25000,"minimum_useful_amount_kopecks":100000}}')`,
		draft, f.org, f.actor, product); err != nil {
		t.Fatal(err)
	}
	return draft, product
}

func verifyDraftSnapshot(t *testing.T, db *pgxpool.Pool, need, draft, product uuid.UUID) {
	t.Helper()
	var matches bool
	err := db.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM credit_needs
		WHERE id=$1 AND source_application_id=$2 AND product_id=$3 AND source_application_version=2
			AND purpose='OTHER' AND purpose_description='Цель' AND requested_amount_kopecks=123456
			AND requested_term_months IS NULL AND max_payment_kopecks=25000 AND minimum_useful_amount_kopecks=100000)`,
		need, draft, product).Scan(&matches)
	if err != nil || !matches {
		t.Fatalf("draft snapshot did not preserve known and unknown fields: %v", err)
	}
}

func readAssistanceEvent(t *testing.T, db *pgxpool.Pool, id uuid.UUID, version int64) *pb.AssistanceEvent {
	t.Helper()
	var data []byte
	if err := db.QueryRow(t.Context(), `SELECT payload FROM assistance_outbox
		WHERE topic='client.assistance.events' AND aggregate_id=$1 AND aggregate_version=$2`, id, version).Scan(&data); err != nil {
		t.Fatal(err)
	}
	event := new(pb.AssistanceEvent)
	if err := proto.Unmarshal(data, event); err != nil {
		t.Fatal(err)
	}
	return event
}

func TestAssistanceRejectsInvalidInput(t *testing.T) {
	handler := New(Params{Assistance: assistancehandler.New(useassistance.New(nil)), Verifier: assistanceVerifier{
		org: uuid.New(), actor: uuid.New(),
	}})
	for _, scenario := range []struct {
		path, body string
		status     int
	}{
		{needPath, `{"requested_amount_kopecks":0}`, 422},
		{needPath, `{"requested_amount_kopecks":null}`, 422},
		{needPath, `{"org_id":"123"}`, 400},
		{needPath, `{}{}`, 400},
		{requestPath, `{"consent_version":1}`, 422},
		{requestPath, `{"consent_version":1,"need_id":"00000000-0000-0000-0000-000000000000","expected_need_version":1}`, 422},
		{requestPath, `{"consent_version":1,"need_id":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa","expected_need_version":1,
		"application_id":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa","expected_application_version":1}`, 422},
	} {
		callAssistance(t, handler, "POST", scenario.path, scenario.body, "client", uuid.New(), "", scenario.status)
	}
}
