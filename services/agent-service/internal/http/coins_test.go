package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/generated"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/jwt"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

type coinReaderFunc func(context.Context, uuid.UUID, *uuid.UUID, int) (model.CoinPage, error)

func (f coinReaderFunc) List(ctx context.Context, id uuid.UUID, after *uuid.UUID, limit int) (model.CoinPage, error) {
	return f(ctx, id, after, limit)
}

func TestCoinHistoryUsesAuthenticatedAgent(t *testing.T) {
	agent, anchor, application, assistance := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	calls := 0
	ledger := coinReaderFunc(func(_ context.Context, owner uuid.UUID, after *uuid.UUID, limit int) (model.CoinPage, error) {
		calls++
		if owner != agent || limit != 1 || after == nil || *after != anchor {
			t.Fatalf("owner=%v limit=%d after=%v", owner, limit, after)
		}
		return model.CoinPage{Balance: 100, Entries: []model.CoinEntry{{ID: uuid.New(), AssistanceID: assistance, ApplicationID: application, Stage: "SUBMISSION", Reason: "PREPARED_APPLICATION_SUBMITTED", Amount: 60, RuleVersion: 1, OccurredAt: time.Now().UTC()}}}, nil
	})
	for _, tc := range []struct {
		role, query string
		status      int
	}{
		{"AGENT", "?cursor=" + anchor.String() + "&limit=1", 200},
		{"", "", 401},
		{"CLIENT", "", 403},
		{"ANALYST", "", 403},
		{"AGENT", "?agent_id=" + agent.String(), 400},
		{"AGENT", "?limit=0", 400},
		{"AGENT", "?limit=101", 400},
		{"AGENT", "?limit=1&limit=2", 400},
		{"AGENT", "?cursor=bad", 400},
	} {
		verifier := &VerifierMock{VerifyFunc: func(context.Context, string) (jwt.Principal, error) {
			return jwt.Principal{UserID: agent, Role: tc.role}, nil
		}}
		handler := New(nil, nil, time.Second, verifier, nil, nil, ledger)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/agent/coins"+tc.query, nil)
		if tc.role != "" {
			req.Header.Set("Authorization", "Bearer test-token")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("role=%q query=%q status=%d response=%s", tc.role, tc.query, w.Code, w.Body.String())
		}
		if tc.status == 200 {
			var body generated.CoinPage
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Balance != 100 || len(body.Items) != 1 || body.Items[0].Amount != 60 || body.Items[0].ApplicationId != application {
				t.Fatalf("body=%+v err=%v", body, err)
			}
		}
	}
	if calls != 1 {
		t.Fatalf("ledger was read %d times", calls)
	}
}
