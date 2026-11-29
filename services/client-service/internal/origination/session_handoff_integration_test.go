package origination

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partneridentity"
)

func handoffFixture(t *testing.T) (reviewFixture, uuid.UUID, uuid.UUID) {
	t.Helper()
	f, authority, user := documentedFixture(t)
	signer, err := partneridentity.NewSigner(f.privatePath, "test", "client-service", "agent-service", "partner-invitations")
	if err != nil {
		t.Fatal(err)
	}
	f.s.signer = signer
	if _, err = f.s.db.Exec(t.Context(), `UPDATE applications SET status='FORMALIZING',submitted_at=now(),client_event_version=1 WHERE id=$1`, f.app); err != nil {
		t.Fatal(err)
	}
	return f, authority, user
}

func issueHandoff(t *testing.T, f reviewFixture, who string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/internal/client/partner-cases/"+f.caseID.String()+"/application", nil)
	r.Header.Set("X-Agent-Authorization", "Bearer "+who)
	w := httptest.NewRecorder()
	f.s.agentApplicationHTTP(w, r)
	return w
}

func handoffSecret(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	if w.Code != 200 {
		t.Fatalf("issue: %d %s", w.Code, w.Body)
	}
	var state api.AgentApplicationState
	if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(state.DocumentsUrl, "/client-access#") {
		t.Fatalf("not a handoff URL: %s", state.DocumentsUrl)
	}
	return strings.TrimPrefix(state.DocumentsUrl, "/client-access#")
}

func resolveHandoff(f reviewFixture, token string) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(map[string]string{"token": token})
	r := httptest.NewRequest(http.MethodPost, sessionHandoffResolve, strings.NewReader(string(raw)))
	w := httptest.NewRecorder()
	f.s.ServeHTTP(w, r)
	return w
}

func TestClientSessionHandoffUsesBoundRepresentativeSurvivesRestartAndDoesNotMutateApplication(t *testing.T) {
	f, _, user := handoffFixture(t)
	// Another valid mandate in the same organization must not change the selected client.
	if _, err := f.s.db.Exec(t.Context(), `INSERT INTO borrower_mandates(org_id,user_id,verified_inn) VALUES($1,$2,'7707083893')`, f.org, uuid.New()); err != nil {
		t.Fatal(err)
	}
	secret := handoffSecret(t, issueHandoff(t, f, "agent"))
	if handoffSecret(t, issueHandoff(t, f, "agent")) != secret {
		t.Fatal("re-reading state rotated a valid link")
	}
	if issueHandoff(t, f, "stranger").Code != 404 {
		t.Fatal("unassigned agent received a link")
	}
	var hash []byte
	if err := f.s.db.QueryRow(t.Context(), `SELECT token_hash FROM client_session_links WHERE application_id=$1`, f.app).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	expected := sha256.Sum256([]byte(secret))
	if string(hash) != string(expected[:]) || string(hash) == secret {
		t.Fatal("bearer secret was not stored as a hash")
	}
	old := f.s
	f.s = New(old.db, old.store, old.users, old.signer, nil, "")
	for range 3 {
		w := resolveHandoff(f, secret)
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("resolve: %d %s", w.Code, w.Body)
		}
		var identity sessionHandoffIdentity
		if err := json.Unmarshal(w.Body.Bytes(), &identity); err != nil {
			t.Fatal(err)
		}
		if identity.UserID != user || identity.OrgID != f.org || identity.ApplicationID != f.app {
			t.Fatalf("wrong client/application: %+v", identity)
		}
	}
	var status string
	if err := f.s.db.QueryRow(t.Context(), `SELECT status FROM applications WHERE id=$1`, f.app).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "FORMALIZING" || f.count(t, `SELECT count(*) FROM applications`) != 1 || f.count(t, `SELECT count(*) FROM outbox WHERE event_type='ContractSigned'`) != 0 {
		t.Fatal("opening link mutated or signed the application")
	}
}

func TestClientSessionHandoffConcurrentStateReadsIssueOneLink(t *testing.T) {
	f, _, _ := handoffFixture(t)
	var wg sync.WaitGroup
	results := make(chan *httptest.ResponseRecorder, 6)
	for range 6 {
		wg.Go(func() { results <- issueHandoff(t, f, "agent") })
	}
	wg.Wait()
	close(results)
	var secret string
	for w := range results {
		got := handoffSecret(t, w)
		if secret != "" && secret != got {
			t.Fatal("concurrent reads returned different bearer links")
		}
		secret = got
	}
	if f.count(t, `SELECT count(*) FROM client_session_links`) != 1 {
		t.Fatal("more than one link issued")
	}
}

func TestClientSessionHandoffRejectsInvalidExpiredRevokedAndReassignedLinks(t *testing.T) {
	for _, kind := range []string{"unknown", "malformed", "expired", "revoked", "mandate_revoked", "representation_revoked", "representation_expired", "wrong_case", "wrong_partner", "grant_revoked", "grant_reassigned", "wrong_inn", "wrong_status"} {
		t.Run(kind, func(t *testing.T) {
			f, authority, user := handoffFixture(t)
			secret := handoffSecret(t, issueHandoff(t, f, "agent"))
			var query string
			var args []any
			switch kind {
			case "unknown":
				secret = strings.Repeat("A", 43)
			case "malformed":
				secret += "="
			case "expired":
				query = `UPDATE client_session_links SET created_at=now()-interval '2 days',expires_at=now()-interval '1 day'`
			case "revoked":
				query = `UPDATE client_session_links SET revoked_at=now()`
			case "mandate_revoked":
				query = `UPDATE borrower_mandates SET revoked_at=now() WHERE org_id=$1 AND user_id=$2`
				args = []any{f.org, user}
			case "representation_revoked":
				query = `UPDATE agent_representations SET revoked_at=now() WHERE id=$1`
				args = []any{authority}
			case "representation_expired":
				query = `UPDATE agent_representations SET verified_at=now()-interval '2 days',expires_at=now()-interval '1 day' WHERE id=$1`
				args = []any{authority}
			case "wrong_case":
				query = `UPDATE agent_representations SET case_id=$2 WHERE id=$1`
				args = []any{authority, uuid.New()}
			case "wrong_partner":
				query = `UPDATE agent_representations SET partner_id=$2 WHERE id=$1`
				args = []any{authority, uuid.New()}
			case "grant_revoked":
				query = `UPDATE client_assistance_grants SET revoked_at=now() WHERE id=$1`
				args = []any{f.in.Identity.GrantId}
			case "grant_reassigned":
				query = `UPDATE client_assistance_grants SET agent_id=$2 WHERE id=$1`
				args = []any{f.in.Identity.GrantId, uuid.New()}
			case "wrong_inn":
				query = `UPDATE borrower_mandates SET verified_inn='6671160003' WHERE org_id=$1 AND user_id=$2`
				args = []any{f.org, user}
			case "wrong_status":
				query = `UPDATE applications SET status='CLOSED' WHERE id=$1`
				args = []any{f.app}
			}
			if query != "" {
				if _, err := f.s.db.Exec(t.Context(), query, args...); err != nil {
					t.Fatal(err)
				}
			}
			w := resolveHandoff(f, secret)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("invalid link accepted: %d %s", w.Code, w.Body)
			}
			if strings.Contains(w.Body.String(), secret) || strings.Contains(w.Body.String(), user.String()) {
				t.Fatal("denial leaked credentials or borrower identity")
			}
		})
	}
}

func TestClientSessionHandoffRenewsExpiredLinkAndPreservesDocumentAccessAfterDisbursement(t *testing.T) {
	f, _, _ := handoffFixture(t)
	old := handoffSecret(t, issueHandoff(t, f, "agent"))
	if _, err := f.s.db.Exec(t.Context(), `UPDATE client_session_links SET created_at=now()-interval '2 days',expires_at=now()-interval '1 day'`); err != nil {
		t.Fatal(err)
	}
	fresh := handoffSecret(t, issueHandoff(t, f, "agent"))
	if fresh == old {
		t.Fatal("expired bearer secret reused")
	}
	if resolveHandoff(f, old).Code != 401 || resolveHandoff(f, fresh).Code != 200 {
		t.Fatal("renewal did not fence old link")
	}
	if _, err := f.s.db.Exec(t.Context(), `UPDATE applications SET status='DISBURSED' WHERE id=$1`, f.app); err != nil {
		t.Fatal(err)
	}
	if resolveHandoff(f, fresh).Code != 200 {
		t.Fatal("issued link no longer opens documents after disbursement")
	}
}

func TestClientSessionHandoffFailsClosedWithoutSigningIdentity(t *testing.T) {
	f, _, _ := handoffFixture(t)
	f.s.signer = nil
	w := issueHandoff(t, f, "agent")
	if w.Code != 503 || f.count(t, `SELECT count(*) FROM client_session_links`) != 0 {
		t.Fatalf("missing signer: %d %s", w.Code, w.Body)
	}
}
