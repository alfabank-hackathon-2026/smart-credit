package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

type analysisReaderFunc func(context.Context, model.GetDocumentContentParams) (model.DocumentAnalysis, error)

func (f analysisReaderFunc) GetDocumentAnalysis(ctx context.Context, params model.GetDocumentContentParams) (model.DocumentAnalysis, error) {
	return f(ctx, params)
}

func TestAnalysisHTTPReadsOnlyCurrentAuthorizedReport(t *testing.T) {
	app, document, org := uuid.New(), uuid.New(), uuid.New()
	for _, tc := range []struct {
		name, role, prefix, state string
		enabled                   bool
		want                      int
	}{
		{"client queued", "CLIENT", "/client", "queued", true, 200},
		{"analyst ready", "ANALYST", "/internal/client", "ready", true, 200},
		{"admin queued", "ADMIN", "/internal/client", "queued", true, 200},
		{"disabled", "CLIENT", "/client", "not_analyzed", false, 404},
		{"hidden while disabled", "CLIENT", "/client", "not_analyzed", false, 404},
		{"missing terminal report", "CLIENT", "/client", "partial", true, 500},
		{"obsolete identity", "CLIENT", "/client", "queued", true, 500},
		{"staff route", "CLIENT", "/internal/client", "ready", true, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			repo := analysisReaderFunc(func(_ context.Context, p model.GetDocumentContentParams) (model.DocumentAnalysis, error) {
				called = true
				if p.AllowPartnerIntake != (tc.role == "ANALYST") {
					t.Fatal("incorrect partner intake permissions")
				}
				if p.ApplicationID != app || p.DocumentID != document || (tc.role == "CLIENT" && p.OrgID != org) || (tc.role == "ANALYST" && p.OrgID != uuid.Nil) {
					t.Fatal("incorrect scope")
				}
				result := model.DocumentAnalysis{DocumentID: document, SHA256: strings.Repeat("a", 64), State: tc.state, ProfileVersion: "p"}
				switch tc.name {
				case "hidden while disabled":
					return model.DocumentAnalysis{}, domain.ErrDocumentNotFound
				case "analyst ready":
					result.Report = json.RawMessage(`{"state":"ready","checks":[{"code":"owner","status":"passed","label":"Owner","message":"Confirmed"}],"fields":[],
						"payment_evidence":{"complete":true,"count":1,"digest":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","rows":[{
						"number":"101","fingerprint":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
						"date":"2025-11-10","direction":"credit","amount":"250000.00","counterparty":"Example","account_suffix":"0012",
						"purpose":"Purchase","line":15,"end_line":24}]}}`)
				case "obsolete identity":
					result.DocumentID = uuid.New()
				}
				return result, nil
			})
			server := New(Params{Verifier: contentVerifier{principal: model.Principal{UserID: uuid.New(), OrgID: org, Role: tc.role}}, DocumentAnalysis: repo, ShowDocumentAnalysis: tc.enabled})
			req := httptest.NewRequest(http.MethodGet, tc.prefix+"/applications/"+app.String()+"/documents/"+document.String()+"/analysis", nil)
			req.Header.Set("Authorization", "Bearer test")
			rec := httptest.NewRecorder()
			server.ServeHTTP(rec, req)
			if rec.Code != tc.want || called != (tc.want != 403) {
				t.Fatalf("unexpected status %d, repository called=%v", rec.Code, called)
			}
			if tc.name == "hidden while disabled" && !strings.Contains(rec.Body.String(), "DOCUMENT_NOT_FOUND") {
				t.Fatal("disabled endpoint disclosed inaccessible document")
			}
			if tc.want == 200 && (rec.Header().Get("Cache-Control") != "no-store" || !strings.Contains(rec.Body.String(), document.String())) {
				t.Fatal("wrong report or cache policy")
			}
			if tc.name == "analyst ready" && !strings.Contains(rec.Body.String(), `"end_line":24`) {
				t.Fatal("authorized response dropped the source row")
			}
		})
	}
}
