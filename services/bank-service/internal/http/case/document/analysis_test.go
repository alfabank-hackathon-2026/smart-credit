package documenthandler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/generated"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/domainerror"
	auth "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/middleware/auth"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/model"
	getcase "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/get"
)

type intakeDocument struct {
	app uuid.UUID
	doc common.DocumentMetadata
}

func (d intakeDocument) Document(_ context.Context, app, id uuid.UUID) (*common.DocumentMetadata, error) {
	if app == d.app && id == d.doc.Id {
		return &d.doc, nil
	}
	return nil, nil
}

func TestAnalysisRequiresMembershipAndCurrentSource(t *testing.T) {
	app, doc := uuid.New(), uuid.New()
	hash := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name           string
		upstream, want int
	}{
		{"ready", 200, 200},
		{"extracted text", 200, 200},
		{"trailing JSON", 200, 502},
		{"intake analyst", 200, 200},
		{"intake admin", 200, 403},
		{"case without document", 200, 404},
		{"replaced source", 200, 502},
		{"wrong document", 200, 502},
		{"revoked", 403, 403},
		{"disabled", 404, 404},
		{"unavailable", 503, 503},
		{"removed during fetch", 200, 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != "/internal/client/applications/"+app.String()+"/documents/"+doc.String()+"/analysis" || r.Header.Get("Authorization") != "Bearer staff" {
					t.Error("wrong resource or identity")
				}
				w.WriteHeader(tc.upstream)
				report := common.DocumentAnalysis{DocumentId: doc, Sha256: hash, ProfileVersion: "v1", State: common.Ready, Checks: []common.DocumentAnalysisCheck{}, Fields: []common.DocumentAnalysisField{}}
				switch tc.name {
				case "extracted text":
					// The default JSON encoder needs six bytes for each of these characters.
					extracted := strings.Repeat("&", 250000) + "\nСрок: 33 месяца"
					report.ExtractedText = &extracted
				case "disabled":
					_ = json.NewEncoder(w).Encode(map[string]string{"code": "DOCUMENT_ANALYSIS_DISABLED"})
					return
				case "wrong document":
					report.DocumentId = uuid.New()
				case "replaced source":
					report.Sha256 = strings.Repeat("b", 64)
				}
				_ = json.NewEncoder(w).Encode(report)
				if tc.name == "trailing JSON" {
					_ = json.NewEncoder(w).Encode(report)
				}
			}))
			defer origin.Close()
			reader := caseReaderFunc(func(context.Context, getcase.Input) (getcase.Output, error) {
				out := getcase.Output{}
				if tc.name != "case without document" && (tc.name != "removed during fetch" || calls.Load() == 0) {
					out.Case.Documents = []model.DocumentMetadata{{ID: doc, SHA256: hash}}
				}
				return out, nil
			})
			h := New(reader, origin.URL, time.Second)
			role := staffVerifier("ANALYST")
			if tc.name == "intake analyst" || tc.name == "intake admin" {
				intake := intakeDocument{app: app, doc: common.DocumentMetadata{Id: doc, Sha256: hash}}
				h = New(nil, origin.URL, time.Second, intake)
				if tc.name == "intake admin" {
					role = "ADMIN"
				}
			}
			endpoint := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				answer, err := h.HandleAnalysis(r.Context(), generated.GetCaseDocumentAnalysisRequestObject{ApplicationId: app, DocumentId: doc})
				if err != nil {
					var failure *domainerror.Error
					if tc.name == "disabled" && (!errors.As(err, &failure) || failure.Code != "DOCUMENT_ANALYSIS_DISABLED") {
						t.Error("feature-off reason lost")
					}
					domainerror.Write(w, r, err)
					return
				}
				if err = answer.VisitGetCaseDocumentAnalysisResponse(w); err != nil {
					t.Error(err)
				}
			})
			req := httptest.NewRequest(http.MethodGet, "/analysis", nil)
			req.Header.Set("Authorization", "Bearer staff")
			rec := httptest.NewRecorder()
			auth.RequireEmployee(role, endpoint).ServeHTTP(rec, req)
			skipsUpstream := tc.name == "case without document" || tc.name == "intake admin"
			if rec.Code != tc.want || (calls.Load() == 0) != skipsUpstream {
				t.Fatalf("status %d, upstream calls %d", rec.Code, calls.Load())
			}
			if rec.Code == 200 && rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("cached personal result")
			}
			if tc.name == "extracted text" {
				var got common.DocumentAnalysis
				if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.ExtractedText == nil || *got.ExtractedText != strings.Repeat("&", 250000)+"\nСрок: 33 месяца" {
					t.Fatal("authorized response truncated extracted text")
				}
			}
		})
	}
}
