package assistance

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/generated/assistanceinternal"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/middleware"
	usecase "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/assistance"
)

type serviceIdentityVerifier interface {
	Verify(string) error
}

type AccessHandler struct {
	assistanceinternal.Unimplemented
	checker *usecase.AccessChecker
	service serviceIdentityVerifier
	agent   middleware.Verifier
}

func NewAccess(checker *usecase.AccessChecker, service serviceIdentityVerifier, agent middleware.Verifier) *AccessHandler {
	return &AccessHandler{checker: checker, service: service, agent: agent}
}

func (h *AccessHandler) Register(router chi.Router) {
	wrapper := assistanceinternal.ServerInterfaceWrapper{
		Handler: h,
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, _ error) {
			problem(w, r, http.StatusBadRequest, "INVALID_ASSISTANCE_ID", "Укажите корректный ID сопровождения.")
		},
	}
	router.Post("/internal/client/assistances/{assistance_id}/check-access", wrapper.CheckAssistanceAccess)
}

func (h *AccessHandler) CheckAssistanceAccess(w http.ResponseWriter, r *http.Request, assistanceID uuid.UUID) {
	if !validateID(w, r, assistanceID) {
		return
	}
	const agentHeader = "X-Agent-Authorization"
	if r.Header.Get("Authorization") == "" || r.Header.Get(agentHeader) == "" {
		problem(w, r, http.StatusBadRequest, "BAD_REQUEST", "Требуются Authorization и X-Agent-Authorization.")
		return
	}
	serviceToken, agentToken := accessBearer(r.Header, "Authorization"), accessBearer(r.Header, agentHeader)
	if serviceToken == "" || agentToken == "" {
		writeIdentityError(w, r, nil)
		return
	}
	if err := h.service.Verify(serviceToken); err != nil {
		writeIdentityError(w, r, err)
		return
	}
	agent, err := h.agent.Verify(r.Context(), agentToken)
	if err != nil {
		writeIdentityError(w, r, err)
		return
	}
	if agent.Role != "AGENT" {
		problem(w, r, http.StatusForbidden, "FORBIDDEN", "Требуется роль AGENT.")
		return
	}

	var body struct {
		AssignmentID uuid.UUID `json:"assignment_id"`
		GrantID      uuid.UUID `json:"grant_id"`
		Scope        struct {
			NeedID        uuid.UUID       `json:"need_id"`
			ApplicationID json.RawMessage `json:"application_id"`
		} `json:"scope"`
	}
	if !decode(w, r, &body) {
		return
	}
	input := api.AccessCheck{AssignmentId: body.AssignmentID, GrantId: body.GrantID, Scope: api.Scope{NeedId: body.Scope.NeedID}}
	if body.Scope.ApplicationID != nil {
		var id *uuid.UUID
		if json.Unmarshal(body.Scope.ApplicationID, &id) != nil {
			problem(w, r, http.StatusBadRequest, "BAD_REQUEST", "Некорректный ID заявки.")
			return
		}
		if id == nil {
			problem(w, r, http.StatusUnprocessableEntity, "INVALID_NULL", "Пропустите application_id, если заявки нет.")
			return
		}
		input.Scope.ApplicationId = id
	}
	decision, err := h.checker.Check(r.Context(), assistanceID, agent.UserID, input)
	switch {
	case err == nil:
		w.Header().Set("Cache-Control", "no-store")
		httpjson.Write(w, http.StatusOK, decision)
	case errors.Is(err, domain.ErrInvalidAccessCheck):
		problem(w, r, http.StatusUnprocessableEntity, "INVALID_ACCESS_CHECK", "Укажите ненулевые ID назначения, разрешения и области доступа.")
	case errors.Is(err, domain.ErrAssistanceNotFound):
		writeError(w, r, err)
	default:
		problem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Проверка доступа временно недоступна.")
	}
}

func accessBearer(headers http.Header, name string) string {
	values := headers.Values(name)
	if len(values) != 1 {
		return ""
	}
	parts := strings.Fields(values[0])
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return parts[1]
}

func writeIdentityError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, domain.ErrIdentityUnavailable) {
		problem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Проверка токена временно недоступна.")
		return
	}
	w.Header().Set("WWW-Authenticate", "Bearer")
	problem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Токен не прошёл проверку.")
}
