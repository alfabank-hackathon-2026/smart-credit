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

func TestAnalysisRequiresMembershipAndCurrentSource(t *testing.T) {
	app, doc := uuid.New(), uuid.New()
	hash := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name           string
		upstream, want int
	}{
		{"ready", 200, 200},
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
				case "disabled":
					_ = json.NewEncoder(w).Encode(map[string]string{"code": "DOCUMENT_ANALYSIS_DISABLED"})
					return
				case "wrong document":
					report.DocumentId = uuid.New()
				case "replaced source":
					report.Sha256 = strings.Repeat("b", 64)
				}
				_ = json.NewEncoder(w).Encode(report)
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
			auth.RequireEmployee(staffVerifier{}, endpoint).ServeHTTP(rec, req)
			if rec.Code != tc.want || (calls.Load() == 0) != (tc.name == "case without document") {
				t.Fatalf("status %d, upstream calls %d", rec.Code, calls.Load())
			}
			if rec.Code == 200 && rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("cached personal result")
			}
		})
	}
}
