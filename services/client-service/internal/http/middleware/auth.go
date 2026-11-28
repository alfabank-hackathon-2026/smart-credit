package middleware

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistantauth"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/domainerror"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

type Verifier interface {
	Verify(context.Context, string) (model.Principal, error)
}

type principalKey struct{}

func Client(ctx context.Context) (model.Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(model.Principal)
	return p, ok && p.Role == "CLIENT" && p.OrgID != uuid.Nil && p.UserID != uuid.Nil
}

func Staff(ctx context.Context) (model.Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(model.Principal)
	return p, ok && p.UserID != uuid.Nil && (p.Role == "ANALYST" || p.Role == "ADMIN")
}

func RequireStaff(verifier Verifier, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization := strings.Fields(r.Header.Get("Authorization"))
		if len(authorization) != 2 || !strings.EqualFold(authorization[0], "Bearer") || verifier == nil {
			unauthorized(w, r)
			return
		}
		p, err := verifier.Verify(r.Context(), authorization[1])
		if err != nil || p.UserID == uuid.Nil {
			unauthorized(w, r)
			return
		}
		if p.Role != "ANALYST" && p.Role != "ADMIN" {
			domainerror.Write(w, domainerror.Problem(r.Context(), http.StatusForbidden, "FORBIDDEN", "Требуется роль ANALYST или ADMIN."))
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, p)))
	})
}

func RequireClient(verifier Verifier, next http.Handler) http.Handler {
	return requireRole(verifier, "CLIENT", next)
}

// RequireAgent only wraps the public cabinet-help route. Case data still goes
// through the existing grant and assignment checks.
func RequireAgent(verifier Verifier, next http.Handler) http.Handler {
	return requireRole(verifier, "AGENT", next)
}

func requireRole(verifier Verifier, role string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization := strings.Fields(r.Header.Get("Authorization"))
		if len(authorization) != 2 || !strings.EqualFold(authorization[0], "Bearer") || verifier == nil {
			unauthorized(w, r)
			return
		}
		p, err := verifier.Verify(r.Context(), authorization[1])
		if errors.Is(err, domain.ErrIdentityUnavailable) && (strings.HasSuffix(r.URL.Path, "/help") || strings.HasSuffix(r.URL.Path, "/credit-guidance") || strings.HasSuffix(r.URL.Path, "/summary")) {
			w.Header().Set("Retry-After", "2")
			httpjson.Problem(w, http.StatusServiceUnavailable, "HELP_SOURCE_UNAVAILABLE")
			return
		}
		if err != nil || p.UserID == uuid.Nil {
			unauthorized(w, r)
			return
		}
		if p.Role != role {
			domainerror.Write(w, domainerror.Problem(r.Context(), http.StatusForbidden, "FORBIDDEN", "Требуется роль "+role+"."))
			return
		}
		if role == "CLIENT" && p.OrgID == uuid.Nil {
			unauthorized(w, r)
			return
		}
		ctx := context.WithValue(r.Context(), principalKey{}, p)
		ctx = assistantauth.WithCheck(ctx, p.UserID.String()+"/"+p.OrgID.String()+"/"+strconv.FormatBool(p.CanSubmit), func(ctx context.Context) error {
			checker, ok := verifier.(interface {
				CheckCurrent(context.Context, string, model.Principal) error
			})
			if !ok {
				return assistantauth.ErrUnavailable
			}
			return checker.CheckCurrent(ctx, authorization[1], p)
		})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func unauthorized(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	domainerror.Write(w, domainerror.Problem(r.Context(), http.StatusUnauthorized, "UNAUTHORIZED", "Требуется действительная сессия."))
}
