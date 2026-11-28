package assessmenthandler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistanthelp"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
	auth "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/middleware/auth"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/jwt"
)

type verifiedStaff struct{ role string }

func (s verifiedStaff) Verify(context.Context, string) (jwt.Principal, error) {
	return jwt.Principal{UserID: uuid.MustParse("5714cf9c-99a5-4b28-a22c-525a84905c13"), Role: s.role}, nil
}

// This projection must remain usable even when no scoring or document tables
// are available. The session-local tables also isolate the test from live cases.
func TestStatusProjectionPostgresRolesAndFreshness(t *testing.T) {
	dsn := os.Getenv("BANK_DATABASE_URL")
	if dsn == "" {
		t.Skip("BANK_DATABASE_URL is not set")
	}
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := tx.Rollback(ctx); err != nil {
			t.Errorf("rollback: %v", err)
		}
	}()
	_, err = tx.Exec(ctx, `CREATE TEMP TABLE cases(id uuid PRIMARY KEY,version bigint,status text,scoring_input_revision bigint DEFAULT 1,assessment_generation bigint DEFAULT 1,audit_version bigint DEFAULT 1);
	CREATE TEMP TABLE audit_log(id uuid PRIMARY KEY,case_id uuid,action text,occurred_at timestamptz,reason text)`)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	_, err = tx.Exec(ctx, `INSERT INTO cases(id,version,status) VALUES($1,1,'MANUAL_REVIEW')`, id)
	if err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec(ctx, `INSERT INTO audit_log VALUES($2,$1,'CASE_RECEIVED','2026-09-01T12:00:00+00','sensitive audit reason'),
	($3,$1,'CASE_TAKEN','2026-09-01T12:01:00+00','sensitive audit reason')`, id, uuid.New(), uuid.New())
	if err != nil {
		t.Fatal(err)
	}
	path := "/backoffice/applications/" + id.String() + "/help?projection=status"
	request := func(role, method, path string, body []byte) *httptest.ResponseRecorder {
		h := auth.RequireEmployee(verifiedStaff{role}, New(tx, nil, "").Wrap(http.NotFoundHandler()))
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		if role != "" {
			req.Header.Set("Authorization", "Bearer test-session")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	for _, tc := range []struct {
		role   string
		status int
	}{{"", 401}, {"CLIENT", 403}, {"AGENT", 403}, {"ADMIN", 200}, {"ANALYST", 200}} {
		w := request(tc.role, "GET", path, nil)
		if w.Code != tc.status {
			t.Fatalf("%s GET %d: %s", tc.role, w.Code, w.Body.String())
		}
		if w.Code != 200 {
			if strings.Contains(w.Body.String(), "ручной разбор") {
				t.Fatal("unauthorized status")
			}
			continue
		}
		var metadata pb.HelpContext
		if err := protojson.Unmarshal(w.Body.Bytes(), &metadata); err != nil {
			t.Fatal(err)
		}
		args := assistanthelp.SelectionRequest{ContextID: metadata.ContextId, SourceRevision: metadata.SourceRevision, CatalogVersion: metadata.CatalogVersion, Mode: "QUESTION", Detail: "CONCISE", Question: "Почему статус не меняется?"}
		body, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		w = request(tc.role, "POST", path, body)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "дело взято в работу") || !strings.Contains(w.Body.String(), "01.09.2026 12:01 UTC") || strings.Contains(w.Body.String(), "sensitive audit reason") {
			t.Fatalf("%s POST %d: %s", tc.role, w.Code, w.Body.String())
		}
		if _, err = tx.Exec(ctx, `UPDATE cases SET version=version+1 WHERE id=$1`, id); err != nil {
			t.Fatal(err)
		}
		w = request(tc.role, "POST", path, body)
		if w.Code != 409 || !strings.Contains(w.Body.String(), "CONTEXT_STALE") {
			t.Fatalf("stale response %d: %s", w.Code, w.Body.String())
		}
	}
	w := request("ANALYST", "GET", strings.Replace(path, id.String(), uuid.NewString(), 1), nil)
	if w.Code != 404 {
		t.Fatalf("missing case: %d %s", w.Code, w.Body.String())
	}
}

func (s verifiedStaff) CheckCurrent(context.Context, string, jwt.Principal) error { return nil }

func TestScopedFinancialProjectionPostgres(t *testing.T) {
	dsn := os.Getenv("BANK_DATABASE_URL")
	if dsn == "" {
		t.Skip("BANK_DATABASE_URL is not set")
	}
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := tx.Rollback(ctx); err != nil {
			t.Errorf("rollback: %v", err)
		}
	}()
	_, err = tx.Exec(ctx, `CREATE TEMP TABLE cases(id uuid PRIMARY KEY,version bigint,status text,assessment_input jsonb, public_reason text,scoring_input_revision bigint,assessment_generation bigint,audit_version bigint DEFAULT 1);
 CREATE TEMP TABLE assessments(case_id uuid,input_revision bigint,assessment_generation bigint,result jsonb)`)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	_, err = tx.Exec(ctx, `INSERT INTO cases VALUES($1,1,'MANUAL_REVIEW','{}','published reason',1,1)`, id)
	if err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec(ctx, `INSERT INTO assessments VALUES($1,1,1,jsonb_build_object('assessment_id','one','valid_until',now()+interval '1 hour','candidates',
 '[{"candidate_id":"first","product_name":"Оборотный","schedule":{"amount_kopecks":10000}},{"candidate_id":"second","product_name":"Сезонный","schedule":{"amount_kopecks":20000}},{"candidate_id":"third","product_name":"Иное","schedule":{"amount_kopecks":30000}}]'::jsonb))`, id)
	if err != nil {
		t.Fatal(err)
	}
	h := New(tx, nil, "")
	view, err := h.helpView(ctx, id, assistanthelp.HelpScope{Financial: true, FinancialTask: "COMPARE_OPTIONS", TargetIDs: []string{"first", "second"}})
	if err != nil {
		t.Fatal(err)
	}
	if view.Public == nil || len(view.Public.Candidates) != 2 || view.Reason != "" || view.Interface != nil || view.Offer != nil {
		t.Fatalf("wrong selection %+v", view)
	}
	t.Run("assessment factors", func(t *testing.T) { verifyAnalystAssessmentFactors(t, tx, id) })
	t.Run("saved source discrepancy", func(t *testing.T) { verifyAnalystSourceReview(t, tx, id) })
	get, err := h.helpView(ctx, id, assistanthelp.HelpScope{List: true, Financial: true, FinancialTask: "options", Picker: pb.TargetKind_TARGET_KIND_OPTION})
	if err != nil || get.Public != nil || len(get.PickerTargets) != 3 {
		t.Fatal("picker projection", err)
	}
	financial, err := h.helpView(ctx, id, assistanthelp.HelpScope{Decision: true})
	if err != nil || financial.Reason != "published reason" || financial.Public != nil {
		t.Fatal("decision projection", err)
	}
	_, err = tx.Exec(ctx, `ALTER TABLE cases ADD product_id uuid,ADD product_version bigint,ADD documents_snapshot jsonb,ADD company_snapshot jsonb,ADD requirements_reference_date date,ADD requested_amount_kopecks bigint,ADD requested_term_months int,ADD purpose_tag text,ADD application_snapshot jsonb;
 CREATE TEMP TABLE products(id uuid,version bigint,requirements_policy_version text,purpose_tags text[],required_document_types text[],min_amount_kopecks bigint,max_amount_kopecks bigint,min_term_months int,max_term_months int);
 CREATE TEMP TABLE info_requests(id uuid,case_id uuid,status text,required_document_types text[],requirements jsonb,created_at timestamptz);
 UPDATE cases SET requested_amount_kopecks=10000,requested_term_months=12,purpose_tag='WORKING_CAPITAL',documents_snapshot='[{"document_id":"provided","document_type":"BANK_STATEMENT","uploaded_at":"2026-01-01T00:00:00Z","file_name":"unneeded-name"}]'`)
	if err != nil {
		t.Fatal(err)
	}
	docs, err := h.helpView(ctx, id, assistanthelp.HelpScope{Requirements: true})
	if err != nil || len(docs.Documents) != 1 || docs.Documents[0].Id != "provided" || docs.Public != nil || docs.Offer != nil {
		t.Fatal("requirements projection", err)
	}
}

func verifyAnalystAssessmentFactors(t *testing.T, tx pgx.Tx, id uuid.UUID) {
	t.Helper()
	ctx := t.Context()
	h := New(tx, nil, "")
	_, err := tx.Exec(ctx, `UPDATE assessments SET result=result||'{
		"financial":{"period_from":"2025-01","period_to":"2025-12","operating_margin_bps":8800},
		"risk":{"grade":"B","factors":[{"factor_id":"operating_margin","unit":"BASIS_POINTS","value":2300,"contribution":20,"max_points":30,"weight_bps":4000}]},
		"checks":{"conclusion":"REVIEW","sources":[{"kind":"REGISTRY","status":"CURRENT","subject_id":"company-id","provenance":{"is_mock":true}}]},
		"changes":[{"path":"risk.grade","previous":"C","current":"B"}],"original_failure_codes":["AMOUNT_LIMIT"]
	}'::jsonb WHERE case_id=$1`, id)
	if err != nil {
		t.Fatal(err)
	}
	v, err := h.helpView(ctx, id, assistanthelp.HelpScope{Financial: true, FinancialTask: "FACTORS"})
	if err != nil {
		t.Fatal(err)
	}
	if v.Public == nil || v.Public.Financial == nil || v.Public.Financial.PeriodFrom != "2025-01" || v.Public.Financial.MarginBPS != 0 || len(v.Public.Candidates) != 0 || len(v.Public.Changes) != 0 || len(v.OriginalFailureCodes) != 0 || v.Offer != nil || v.Preferences != nil {
		t.Fatal("invalid financial factor projection", v)
	}
	if v.Risk == nil || len(v.Risk.Factors) != 1 || v.Risk.Factors[0].Value != 2300 || v.Risk.Factors[0].WeightBPS != 0 || v.Risk.Grade != "" {
		t.Fatal("invalid risk factor projection", v.Risk)
	}
	if v.Checks == nil || len(v.Checks.Sources) != 1 || v.Checks.Sources[0].SubjectID != "" || !v.Checks.Sources[0].Provenance.IsMock || v.Checks.Conclusion != "" {
		t.Fatal("invalid checks projection", v.Checks)
	}
	verifyAnalystFactorNavigation(t, h, id)
}

func verifyAnalystFactorNavigation(t *testing.T, h *Handler, id uuid.UUID) {
	t.Helper()
	handler := auth.RequireEmployee(verifiedStaff{"ANALYST"}, h.Wrap(http.NotFoundHandler()))
	path := "/backoffice/applications/" + id.String() + "/help"
	request := func(method, path string, body []byte) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer synthetic")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %d %s", method, w.Code, w.Body)
		}
		return w
	}
	w := request(http.MethodGet, path+"?projection=metadata", nil)
	var c pb.HelpContext
	if err := protojson.Unmarshal(w.Body.Bytes(), &c); err != nil {
		t.Fatal(err)
	}
	input, err := json.Marshal(assistanthelp.SelectionRequest{ContextID: c.ContextId, SourceRevision: c.SourceRevision, CatalogVersion: c.CatalogVersion, Mode: "QUESTION", Detail: "DETAILED", Question: "Какие факторы повлияли на оценку риска?"})
	if err != nil {
		t.Fatal(err)
	}
	w = request(http.MethodPost, path, input)
	var answer pb.HelpResponse
	if err := protojson.Unmarshal(w.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.GetStatus() != pb.AnswerStatus_ANSWER_STATUS_ANSWERED || !strings.Contains(w.Body.String(), "Операционная рентабельность") || strings.Contains(w.Body.String(), "Сезонный") || strings.Contains(w.Body.String(), "company-id") {
		t.Fatalf("unexpected analyst response %s", w.Body)
	}
	for _, action := range answer.GetActions() {
		if action.Kind != pb.ActionKind_ACTION_KIND_OPEN_FACTOR {
			t.Fatal("unrelated analyst navigation", action)
		}
	}
}

func verifyAnalystSourceReview(t *testing.T, tx pgx.Tx, id uuid.UUID) {
	t.Helper()
	ctx := t.Context()
	now := time.Now().UTC()
	reported, declared := int64(90000), int64(60000)
	provenance := assessment.Provenance{SourceRef: "finance-report", ObservedAt: now, Quality: "VERIFIED"}
	_, issues := assessment.Normalize(assessment.Input{AsOf: now, Sources: assessment.Sources{Financials: &assessment.FinancialInput{Currency: "RUB", InitialCashKopecks: &reported, Provenance: provenance}}, Submission: assessment.Submission{Financials: &assessment.FinancialInput{Currency: "RUB", InitialCashKopecks: &declared, Provenance: provenance}}})
	if len(issues) != 1 || issues[0].Code != "SOURCE_CONFLICT" {
		t.Fatal(issues)
	}
	raw, err := json.Marshal(issues)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `ALTER TABLE cases ADD assignee_id uuid DEFAULT '5714cf9c-99a5-4b28-a22c-525a84905c13'`); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `UPDATE assessments SET result=jsonb_set(result,'{issues}',$1::jsonb) WHERE case_id=$2`, raw, id); err != nil {
		t.Fatal(err)
	}
	path := "/backoffice/applications/" + id.String() + "/help"
	request := func(role, method, path string, body []byte) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer session")
		w := httptest.NewRecorder()
		auth.RequireEmployee(verifiedStaff{role}, New(tx, nil, "").Wrap(http.NotFoundHandler())).ServeHTTP(w, req)
		return w
	}
	w := request("ANALYST", http.MethodGet, path+"?projection=metadata", nil)
	var c pb.HelpContext
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if err = protojson.Unmarshal(w.Body.Bytes(), &c); err != nil {
		t.Fatal(err)
	}
	raw, err = json.Marshal(assistanthelp.SelectionRequest{ContextID: c.ContextId, SourceRevision: c.SourceRevision, CatalogVersion: c.CatalogVersion, Mode: "QUESTION", Detail: "CONCISE", Question: "Выручка в анкете не совпадает с выпиской. Какой следующий шаг?"})
	if err != nil {
		t.Fatal(err)
	}
	if denied := request("CLIENT", http.MethodPost, path, raw); denied.Code != http.StatusForbidden {
		t.Fatal(denied.Code, denied.Body)
	}
	w = request("ANALYST", http.MethodPost, path, raw)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Заявленные и полученные финансовые данные различаются") || !strings.Contains(w.Body.String(), "сверьте") || strings.Contains(w.Body.String(), "Сезонный") || strings.Contains(w.Body.String(), "90000") {
		t.Fatalf("incorrect financial source evidence: %d %s", w.Code, w.Body)
	}
	verifyMixedRate(t, tx, id, &c, func(body []byte) *httptest.ResponseRecorder { return request("ANALYST", http.MethodPost, path, body) })
	if _, err = tx.Exec(ctx, `UPDATE cases SET assignee_id=$2 WHERE id=$1`, id, uuid.New()); err != nil {
		t.Fatal(err)
	}
	w = request("ANALYST", http.MethodPost, path, raw)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "назначенный аналитик") || strings.Contains(w.Body.String(), "сверьте заявленные") {
		t.Fatalf("wrong step for unassigned analyst: %d %s", w.Code, w.Body)
	}
	if _, err = tx.Exec(ctx, `UPDATE assessments SET result=result-'issues' WHERE case_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	w = request("ANALYST", http.MethodPost, path, raw)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "Заявленные и полученные финансовые данные различаются") {
		t.Fatalf("unverified source discrepancy: %d %s", w.Code, w.Body)
	}
}

func verifyMixedRate(t *testing.T, tx pgx.Tx, id uuid.UUID, c *pb.HelpContext, ask func([]byte) *httptest.ResponseRecorder) {
	t.Helper()
	ctx := t.Context()
	if _, err := tx.Exec(ctx, `UPDATE assessments SET result=jsonb_set(result,'{candidates,0,schedule,rate_bps}','1450') WHERE case_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	terms, err := json.Marshal(assistanthelp.SelectionRequest{ContextID: c.ContextId, SourceRevision: c.SourceRevision, CatalogVersion: c.CatalogVersion, Mode: "QUESTION", Detail: "CONCISE", Question: "Сверьте данные в анкете и выписке. Какова ставка?"})
	if err != nil {
		t.Fatal(err)
	}
	w := ask(terms)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "14,50%") || !strings.Contains(w.Body.String(), "Заявленные и полученные финансовые данные различаются") || strings.Contains(w.Body.String(), "100,00 руб.") {
		t.Fatalf("unverified mixed question: %d %s", w.Code, w.Body)
	}
	t.Run("active offer rate", func(t *testing.T) {
		if _, err := tx.Exec(ctx, `CREATE TEMP TABLE offers(id uuid,case_id uuid,product_name text,amount_kopecks bigint,term_months int,rate_bps int,status text,created_at timestamptz,expires_at timestamptz)`); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO offers VALUES($1,$2,'Опубликованная оферта',830000000,12,1725,'AVAILABLE',now(),now()+interval '1 hour')`, uuid.New(), id); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `UPDATE cases SET status='OFFER' WHERE id=$1`, id); err != nil {
			t.Fatal(err)
		}
		reply := ask(terms)
		if reply.Code != http.StatusOK || !strings.Contains(reply.Body.String(), "17,25%") || strings.Contains(reply.Body.String(), "14,50%") || strings.Contains(reply.Body.String(), "8 300 000") {
			t.Fatalf("offer terms: %d %s", reply.Code, reply.Body)
		}
		if _, err := tx.Exec(ctx, `UPDATE cases SET status='MANUAL_REVIEW' WHERE id=$1`, id); err != nil {
			t.Fatal(err)
		}
	})
}
