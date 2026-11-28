package documenthandler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"mime"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/documentdelivery"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/generated"
	auth "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/middleware/auth"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/jwt"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/model"
	getcase "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/get"
)

type caseReaderFunc func(context.Context, getcase.Input) (getcase.Output, error)

func (f caseReaderFunc) Execute(ctx context.Context, in getcase.Input) (getcase.Output, error) {
	return f(ctx, in)
}

type staffVerifier string

func (role staffVerifier) Verify(context.Context, string) (jwt.Principal, error) {
	return jwt.Principal{UserID: uuid.New(), Role: string(role)}, nil
}

func TestBankPDFRequiresCaseAndDocumentAndPreservesOriginal(t *testing.T) {
	content := []byte("%PDF-1.4\n%%EOF\n")
	hash := sha256.Sum256(content)
	id, doc := uuid.New(), uuid.New()
	for _, scenario := range []string{"inline", "download", "missing document", "missing case", "checksum mismatch"} {
		t.Run(scenario, func(t *testing.T) {
			var upstreamCalls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstreamCalls.Add(1)
				if r.Header.Get("Authorization") != "Bearer staff" {
					t.Error("missing forwarded staff identity")
				}
				_, _ = w.Write(content)
			}))
			defer upstream.Close()
			reader := caseReaderFunc(func(context.Context, getcase.Input) (getcase.Output, error) {
				if scenario == "missing case" {
					return getcase.Output{}, getcase.ErrNotFound
				}
				result := getcase.Output{}
				if scenario != "missing document" {
					checksum := hex.EncodeToString(hash[:])
					if scenario == "checksum mismatch" {
						checksum = "wrong"
					}
					result.Case.Documents = []model.DocumentMetadata{{ID: doc, FileName: "Выписка.pdf", SHA256: checksum}}
				}
				return result, nil
			})
			h := New(reader, upstream.URL, time.Second)
			var failure error
			endpoint := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				response, err := h.Handle(r.Context(), generated.GetCaseDocumentContentRequestObject{ApplicationId: id, DocumentId: doc})
				failure = err
				if err == nil {
					if err := response.VisitGetCaseDocumentContentResponse(w); err != nil {
						t.Error(err)
					}
				}
			})
			query := ""
			if scenario == "download" {
				query = "?download=true"
			}
			request := httptest.NewRequest("GET", "/content"+query, nil)
			request.Header.Set("Authorization", "Bearer staff")
			recorder := httptest.NewRecorder()
			auth.RequireEmployee(staffVerifier("ANALYST"), documentdelivery.Preference(endpoint)).ServeHTTP(recorder, request)
			if scenario == "missing document" || scenario == "missing case" {
				if failure == nil || upstreamCalls.Load() != 0 {
					t.Fatal("document read without case membership")
				}
				return
			}
			if scenario == "checksum mismatch" {
				if failure == nil {
					t.Fatal("changed original accepted")
				}
				return
			}
			if failure != nil || !bytes.Equal(recorder.Body.Bytes(), content) || recorder.Header().Get("Content-Type") != "application/pdf" {
				t.Fatalf("original response: %v", failure)
			}
			kind, _, err := mime.ParseMediaType(recorder.Header().Get("Content-Disposition"))
			want := "inline"
			if scenario == "download" {
				want = "attachment"
			}
			if err != nil || kind != want {
				t.Fatal("wrong browser disposition")
			}
		})
	}
}
