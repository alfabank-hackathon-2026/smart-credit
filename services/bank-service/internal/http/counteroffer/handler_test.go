package counterofferhandler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	core "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/counteroffer"
	auth "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/middleware/auth"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/jwt"
)

type verifier struct {
	role  string
	actor uuid.UUID
}

func (v verifier) Verify(context.Context, string) (jwt.Principal, error) {
	return jwt.Principal{UserID: v.actor, Role: v.role}, nil
}

type txStub struct{ calls int }

func (s *txStub) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	s.calls++
	return fn(ctx)
}

type replacerStub struct {
	calls           int
	app, actor, key uuid.UUID
	version         int64
	body            partner.CounterofferReplacement
	err             error
}

func (s *replacerStub) ReplaceCounteroffer(_ context.Context, app, actor, key uuid.UUID, version int64, body partner.CounterofferReplacement) (partner.BankCounterofferReview, error) {
	s.calls++
	s.app, s.actor, s.key, s.version, s.body = app, actor, key, version, body
	return partner.BankCounterofferReview{CaseVersion: 40, Review: partner.CounterofferReview{Version: 9}}, s.err
}

func serve(t *testing.T, h *Handler, method, path, body, etag, role string, actor, key uuid.UUID) *httptest.ResponseRecorder {
	t.Helper()
	r := chi.NewRouter()
	h.Register(r)
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer test")
	req.Header.Set("Content-Type", "application/json")
	if etag != "" {
		req.Header.Set("If-Match", etag)
	}
	if key != uuid.Nil {
		req.Header.Set("Idempotency-Key", key.String())
	}
	w := httptest.NewRecorder()
	auth.RequireEmployee(verifier{role: role, actor: actor}, r).ServeHTTP(w, req)
	return w
}

func TestGetUsesReviewVersionAndNoStore(t *testing.T) {
	calls := 0
	app := uuid.New()
	h := &Handler{get: func(_ context.Context, id uuid.UUID) (partner.BankCounterofferReview, error) {
		calls++
		if id != app {
			t.Fatal("wrong app")
		}
		return partner.BankCounterofferReview{CaseVersion: 40, Review: partner.CounterofferReview{Version: 9}}, nil
	}}
	w := serve(t, h, http.MethodGet, "/backoffice/applications/"+app.String()+"/counteroffer-review", "", "", "ANALYST", uuid.New(), uuid.Nil)
	if w.Code != 200 || w.Header().Get("ETag") != `"9"` || w.Header().Get("Cache-Control") != "no-store" || calls != 1 {
		t.Fatalf("response=%d %v %s calls=%d", w.Code, w.Header(), w.Body.String(), calls)
	}
}

func TestGetRejectsOtherRolesBeforeReading(t *testing.T) {
	for _, role := range []string{"ADMIN", "CLIENT", "AGENT"} {
		t.Run(role, func(t *testing.T) {
			h := &Handler{get: func(context.Context, uuid.UUID) (partner.BankCounterofferReview, error) {
				t.Fatal("unauthorised read")
				return partner.BankCounterofferReview{}, nil
			}}
			w := serve(t, h, http.MethodGet, "/backoffice/applications/"+uuid.NewString()+"/counteroffer-review", "", "", role, uuid.New(), uuid.Nil)
			if w.Code != 403 {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
		})
	}
}

func replacementBody() string {
	return `{"negotiation_id":"` + uuid.NewString() + `","proposal_version":2,"bank_explanation":"Пожелания учтены","internal_comment":"Банковский аудит","offer":{"product_id":"` + uuid.NewString() + `","amount":{"amount_kopecks":100000,"currency":"RUB"},"term_months":12,"rate_bps":1300}}`
}

func TestReplaceUsesReviewPreconditionAndActor(t *testing.T) {
	repo := &replacerStub{}
	tx := &txStub{}
	h := &Handler{enabled: true, replacer: repo, transactions: tx}
	app, actor, key := uuid.New(), uuid.New(), uuid.New()
	w := serve(t, h, http.MethodPost, "/backoffice/applications/"+app.String()+"/counteroffer-review/revisions", replacementBody(), `"8"`, "ANALYST", actor, key)
	if w.Code != 200 || w.Header().Get("ETag") != `"9"` || w.Header().Get("Cache-Control") != "no-store" || repo.version != 8 || repo.app != app || repo.actor != actor || repo.key != key || tx.calls != 1 {
		t.Fatalf("response=%d %s input=%+v tx=%d", w.Code, w.Body.String(), repo, tx.calls)
	}
	if repo.body.InternalComment == nil || *repo.body.InternalComment != "Банковский аудит" {
		t.Fatalf("body=%+v", repo.body)
	}
}

func TestReplaceInvalidPreconditionsDoNotStartTransaction(t *testing.T) {
	for _, etag := range []string{"8", `W/"8"`, `"0"`, `"-1"`, `"+8"`, `"9223372036854775808"`, `" 8"`} {
		t.Run(etag, func(t *testing.T) {
			tx := &txStub{}
			repo := &replacerStub{}
			h := &Handler{enabled: true, replacer: repo, transactions: tx}
			w := serve(t, h, http.MethodPost, "/backoffice/applications/"+uuid.NewString()+"/counteroffer-review/revisions", replacementBody(), etag, "ANALYST", uuid.New(), uuid.New())
			if w.Code != 400 || tx.calls != 0 || repo.calls != 0 {
				t.Fatalf("status=%d tx=%d repo=%d body=%s", w.Code, tx.calls, repo.calls, w.Body.String())
			}
		})
	}
}

func TestDisabledReplacementDoesNotStartTransaction(t *testing.T) {
	tx := &txStub{}
	repo := &replacerStub{}
	h := &Handler{replacer: repo, transactions: tx}
	w := serve(t, h, http.MethodPost, "/backoffice/applications/"+uuid.NewString()+"/counteroffer-review/revisions", replacementBody(), `"8"`, "ANALYST", uuid.New(), uuid.New())
	if w.Code != 503 || tx.calls != 0 || repo.calls != 0 || !strings.Contains(w.Body.String(), "COUNTEROFFER_ACCESS_UNAVAILABLE") {
		t.Fatalf("status=%d tx=%d body=%s", w.Code, tx.calls, w.Body.String())
	}
}

func TestCounterofferErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{core.ErrNotFound, 404, "NOT_FOUND"}, {core.ErrForbidden, 403, "CASE_NOT_ASSIGNED"}, {core.ErrVersion, 409, "COUNTEROFFER_VERSION_CONFLICT"}, {core.ErrState, 409, "COUNTEROFFER_STATE_CONFLICT"}, {core.ErrIdempotency, 409, "IDEMPOTENCY_CONFLICT"}, {core.ErrInvalid, 400, "INVALID_REQUEST"}, {errors.New("database down"), 500, "INTERNAL_ERROR"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			tx := &txStub{}
			repo := &replacerStub{err: tc.err}
			h := &Handler{enabled: true, replacer: repo, transactions: tx}
			w := serve(t, h, http.MethodPost, "/backoffice/applications/"+uuid.NewString()+"/counteroffer-review/revisions", replacementBody(), `"8"`, "ANALYST", uuid.New(), uuid.New())
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
		})
	}
}
