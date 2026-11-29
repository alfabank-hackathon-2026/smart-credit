package origination

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

func documentedFixture(t *testing.T) (reviewFixture, uuid.UUID, uuid.UUID) {
	t.Helper()
	f := newReviewFixture(t)
	var user uuid.UUID
	if err := f.s.db.QueryRow(t.Context(), `SELECT requested_by FROM client_assistances WHERE id=$1`, f.help).Scan(&user); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.Exec(t.Context(), `INSERT INTO borrower_mandates(org_id,user_id,verified_inn) VALUES($1,$2,'7707083893') ON CONFLICT DO NOTHING`, f.org, user); err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	pdf := []byte("%PDF-1.4\nverified signed agency authority\n%%EOF")
	sum := sha256.Sum256(pdf)
	if _, err := f.s.db.Exec(t.Context(), `INSERT INTO agent_representations(id,org_id,representative_user_id,partner_id,case_id,evidence_pdf,evidence_sha256,evidence_reference,allowed_items,verified_by,expires_at) VALUES($1,$2,$3,$4,$5,$6,$7,'verified signed authority','{}',$8,now()+interval '1 day')`, id, f.org, user, f.in.Identity.PartnerId, f.caseID, pdf, hex.EncodeToString(sum[:]), uuid.New()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.Exec(t.Context(), `UPDATE partner_applications SET representation_id=$2 WHERE application_id=$1`, f.app, id); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.Exec(t.Context(), `UPDATE applications SET status='DRAFT',submitted_at=NULL,client_event_version=0 WHERE id=$1`, f.app); err != nil {
		t.Fatal(err)
	}
	f.s.users = testUsers{"agent": {UserID: f.in.Identity.AgentId, Role: "AGENT"}, "stranger": {UserID: uuid.New(), Role: "AGENT"}}
	return f, id, user
}

func agentCommand(t *testing.T, f reviewFixture, who string, key uuid.UUID, version int64) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/internal/client/partner-cases/"+f.caseID.String()+"/application", bytes.NewBufferString(`{"action":"SUBMIT"}`))
	req.Header.Set("X-Agent-Authorization", "Bearer "+who)
	req.Header.Set("Idempotency-Key", key.String())
	req.Header.Set("If-Match", `"`+jsonNumber(version)+`"`)
	w := httptest.NewRecorder()
	f.s.agentApplicationHTTP(w, req)
	return w
}

func jsonNumber(n int64) string { raw, _ := json.Marshal(n); return string(raw) }

func TestDocumentedAgentSubmissionWithoutClientAndConcurrentReplay(t *testing.T) {
	f, _, _ := documentedFixture(t)
	var version int64
	if err := f.s.db.QueryRow(t.Context(), `SELECT version FROM applications WHERE id=$1`, f.app).Scan(&version); err != nil {
		t.Fatal(err)
	}
	key := uuid.New()
	var wg sync.WaitGroup
	codes := make(chan int, 8)
	for range 8 {
		wg.Go(func() { codes <- agentCommand(t, f, "agent", key, version).Code })
	}
	wg.Wait()
	close(codes)
	for code := range codes {
		if code != 200 {
			t.Fatalf("concurrent command status=%d", code)
		}
	}
	for _, q := range []string{`SELECT count(*) FROM applications`, `SELECT count(*) FROM outbox WHERE event_type='ApplicationSubmitted'`, `SELECT count(*) FROM timeline_entries WHERE action='SUBMITTED' AND actor_type='AGENT'`} {
		if n := f.count(t, q); n != 1 {
			t.Fatalf("expected one durable fact, got %d: %s", n, q)
		}
	}
	// Replay after restart of the service object uses persisted state and keys.
	old := f.s
	f.s = New(old.db, old.store, old.users, nil, nil, "")
	if w := agentCommand(t, f, "agent", key, version); w.Code != 200 {
		t.Fatalf("restart replay: %d %s", w.Code, w.Body)
	}
}

func TestDocumentedAuthorityRevocationAndIdentityBlocksCommands(t *testing.T) {
	for _, kind := range []string{"stranger", "revoked", "expired", "mandate_revoked", "grant_revoked", "wrong_partner", "wrong_case"} {
		t.Run(kind, func(t *testing.T) {
			f, id, user := documentedFixture(t)
			who := "agent"
			var query string
			var arg any = id
			switch kind {
			case "stranger":
				who = "stranger"
			case "revoked":
				query = `UPDATE agent_representations SET revoked_at=now() WHERE id=$1`
			case "expired":
				query = `UPDATE agent_representations SET verified_at=now()-interval '2 days',expires_at=now()-interval '1 day' WHERE id=$1`
			case "mandate_revoked":
				query = `UPDATE borrower_mandates SET revoked_at=now() WHERE user_id=$1`
				arg = user
			case "grant_revoked":
				query = `UPDATE client_assistance_grants SET revoked_at=now() WHERE assistance_id=$1`
				arg = f.help
			case "wrong_partner":
				query = `UPDATE agent_representations SET partner_id=gen_random_uuid() WHERE id=$1`
			case "wrong_case":
				query = `UPDATE agent_representations SET case_id=gen_random_uuid() WHERE id=$1`
			}
			if query != "" {
				if _, err := f.s.db.Exec(t.Context(), query, arg); err != nil {
					t.Fatal(err)
				}
			}
			w := agentCommand(t, f, who, uuid.New(), 1)
			if w.Code != 403 && w.Code != 404 {
				t.Fatalf("expected denial: %d %s", w.Code, w.Body)
			}
			if n := f.count(t, `SELECT count(*) FROM outbox WHERE event_type='ApplicationSubmitted'`); n != 0 {
				t.Fatal("unauthorized submission committed")
			}
		})
	}
}

func TestRepresentationRevocationSerializesWithCommand(t *testing.T) {
	f, id, _ := documentedFixture(t)
	tx, err := f.s.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if err = lockRepresentation(t.Context(), tx, id, f.org, f.in.Identity.PartnerId, f.caseID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := f.s.db.Exec(context.Background(), `UPDATE agent_representations SET revoked_at=now() WHERE id=$1`, id)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("revocation overtook authority lock: %v", err)
	case <-time.After(80 * time.Millisecond):
	}
	if err = tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("revocation stuck")
	}
	if w := agentCommand(t, f, "agent", uuid.New(), 1); w.Code != 403 {
		t.Fatalf("revoked authority accepted: %d", w.Code)
	}
}

func TestAgentApplicationProjectionExcludesPrivateState(t *testing.T) {
	a := model.Application{ID: uuid.New(), Status: "NEEDS_INFO", Version: 2, PurposeDescription: "private answer", PublicReason: pointer("private bank analysis"), Documents: []model.ApplicationDocument{{FileName: "private.pdf", ID: uuid.New()}}, Company: model.Company{Name: "secret"}}
	raw, err := json.Marshal(agentApplicationState(a))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"private", "secret", "\"documents\":", "company", "public_reason"} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatalf("projection leaked %s: %s", secret, raw)
		}
	}
}

func pointer(s string) *string { return &s }

func TestAgentAssessmentSummary(t *testing.T) {
	now := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC)
	raw := []byte(`{"schema_version":1,"status":"READY_FOR_CONFIRMATION","as_of":"2026-11-10T09:00:00Z","valid_until":"2026-11-10T12:00:00Z",
		"financial":{"private":"client only"},"issues":[{"message":"private statement"}],"checks":{"sources":["private"]},"risk":{"score":950},
		"candidates":[{"product_name":"SME","schedule":{"amount_kopecks":1000050,"term_months":12,"rate_bps":1650,"payment_kopecks":11234,"payments":[{}]},"valid_until":"2026-11-10T11:00:00Z","base":[{}]},
		{"product_name":"expired","valid_until":"2026-11-10T09:00:00Z"}]}`)
	current := agentAssessmentSummary(raw, false, now)
	if current == nil || current.Options == nil || len(*current.Options) != 1 {
		t.Fatalf("expected one option, got %+v", current)
	}
	encoded, err := json.Marshal(current)
	if err != nil {
		t.Fatal(err)
	}
	var actual, want any
	const expected = `{"freshness":"CURRENT","status":"READY_FOR_CONFIRMATION","as_of":"2026-11-10T09:00:00Z","valid_until":"2026-11-10T12:00:00Z","options":[{"product_name":"SME","amount_kopecks":1000050,"term_months":12,"rate_bps":1650,"payment_kopecks":11234,"valid_until":"2026-11-10T11:00:00Z"}]}`
	if json.Unmarshal(encoded, &actual) != nil || json.Unmarshal([]byte(expected), &want) != nil || !reflect.DeepEqual(actual, want) {
		t.Fatalf("unexpected public fields: %s", encoded)
	}
	for _, tc := range []struct {
		raw       []byte
		pending   bool
		clock     time.Time
		freshness string
	}{
		{raw, true, now, "PENDING"}, {nil, false, now, "PENDING"}, {raw, false, now.Add(2 * time.Hour), "STALE"},
	} {
		got := agentAssessmentSummary(tc.raw, tc.pending, tc.clock)
		if got == nil || string(got.Freshness) != tc.freshness || got.Status != nil || got.Options != nil {
			t.Fatalf("unexpected result: %+v", got)
		}
	}
	if agentAssessmentSummary([]byte(`{"schema_version":99}`), false, now) != nil {
		t.Fatal("unexpected historical format")
	}
}

func TestAgentAssessmentReadAccess(t *testing.T) {
	f, representation, _ := documentedFixture(t)
	if _, err := f.s.db.Exec(t.Context(), `UPDATE applications SET status='UNDER_REVIEW', submitted_at=now(),client_event_version=1, public_assessment=jsonb_build_object('schema_version',1,'status','MANUAL_REVIEW','as_of',now(),'valid_until',now()+interval '1 day') WHERE id=$1`, f.app); err != nil {
		t.Fatal(err)
	}
	read := func(path, who string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-Agent-Authorization", "Bearer "+who)
		w := httptest.NewRecorder()
		f.s.agentApplicationHTTP(w, req)
		return w
	}
	path := "/internal/client/partner-cases/" + f.caseID.String() + "/application"
	check := func(w *httptest.ResponseRecorder, status int, hasSummary bool) {
		t.Helper()
		if w.Code != status || bytes.Contains(w.Body.Bytes(), []byte(`"assessment_summary"`)) != hasSummary {
			t.Fatalf("status %d, summary expected %v", w.Code, hasSummary)
		}
	}
	check(read(path, "agent"), 200, true)
	check(read(path, "stranger"), 404, false)
	check(read("/internal/client/assistances/"+f.caseID.String()+"/workspace/application", "agent"), 200, false)
	if _, err := f.s.db.Exec(t.Context(), `UPDATE applications SET status='TERMS_NEGOTIATION' WHERE id=$1`, f.app); err != nil {
		t.Fatal(err)
	}
	check(read(path, "agent"), 200, false)
	if _, err := f.s.db.Exec(t.Context(), `UPDATE agent_representations SET revoked_at=now() WHERE id=$1`, representation); err != nil {
		t.Fatal(err)
	}
	check(read(path, "agent"), 403, false)
}
