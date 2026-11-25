package authmiddleware

import (
	"context"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/agentidentity"
)

func AgentID(ctx context.Context) (uuid.UUID, bool) {
	return agentidentity.Subject(ctx)
}

func RequireAgent(verifier Verifier, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" {
			next.ServeHTTP(w, r)

			return
		}
		authorization := strings.Fields(r.Header.Get("Authorization"))
		if len(authorization) != 2 || !strings.EqualFold(authorization[0], "Bearer") || verifier == nil {
			unauthorized(w)

			return
		}
		principal, err := verifier.Verify(r.Context(), authorization[1])
		if err != nil || principal.UserID == uuid.Nil {
			unauthorized(w)

			return
		}

		if principal.Role != "AGENT" {
			httpjson.Problem(w, http.StatusForbidden, "FORBIDDEN")

			return
		}
		ctx := agentidentity.WithVerifiedToken(r.Context(), principal.UserID, authorization[1])
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	httpjson.Problem(w, http.StatusUnauthorized, "UNAUTHORIZED")
}
