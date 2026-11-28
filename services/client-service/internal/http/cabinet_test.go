package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	assessmenthandler "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/assessment"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

type cabinetIdentity struct{ verifierMock }

func (m cabinetIdentity) CheckCurrent(_ context.Context, _ string, _ model.Principal) error {
	return nil
}

func TestCabinetRoutesEnforceRole(t *testing.T) {
	for _, tc := range []struct {
		role, path string
		status     int
	}{
		{"CLIENT", "/client/help", http.StatusOK},
		{"AGENT", "/agent/help", http.StatusOK},
		{"CLIENT", "/agent/help", http.StatusForbidden},
		{"AGENT", "/client/help", http.StatusForbidden},
		{"ANALYST", "/agent/help", http.StatusForbidden},
	} {
		t.Run(tc.role+tc.path, func(t *testing.T) {
			principal := model.Principal{Role: tc.role, UserID: uuid.New()}
			if tc.role == "CLIENT" {
				principal.OrgID = uuid.New()
			}
			h := New(Params{Verifier: cabinetIdentity{verifierMock{principal}}, Assessment: assessmenthandler.New(nil, "")})
			r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(`{"question":"Какая сегодня погода?"}`))
			r.Header.Set("Authorization", "Bearer test")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status || tc.status == 200 && !strings.Contains(w.Body.String(), `"kind":"outside"`) {
				t.Fatalf("HTTP %d %s", w.Code, w.Body)
			}
		})
	}
}
