package assistance

import (
	"context"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	generated "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/generated/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/domainerror"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/etag"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/middleware"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

type Usecase interface {
	CreateNeed(context.Context, model.AssistanceCommand, api.CreateNeed) (api.Need, error)
	Request(context.Context, model.AssistanceCommand, model.AssistanceRequest) (api.Assistance, error)
	Get(context.Context, uuid.UUID, uuid.UUID) (api.Assistance, error)
	List(ctx context.Context, org uuid.UUID, application *uuid.UUID, limit *int, cursor *string) ([]api.Assistance, *string, error)
	Cancel(context.Context, model.AssistanceCommand, uuid.UUID, int64) (api.Assistance, error)
}

type Handler struct{ usecase Usecase }

func New(usecase Usecase) *Handler { return &Handler{usecase: usecase} }

var _ generated.ServerInterface = (*Handler)(nil)

func (h *Handler) CreateCreditNeed(w http.ResponseWriter, r *http.Request, params generated.CreateCreditNeedParams) {
	cmd, ok := command(w, r, params.IdempotencyKey)
	if !ok {
		return
	}
	var input api.CreateNeed
	if !decode(w, r, &input) {
		return
	}
	need, err := h.usecase.CreateNeed(r.Context(), cmd, input)
	if err != nil {
		writeError(w, r, err)
		return
	}
	write(w, http.StatusCreated, need.NeedVersion, need)
}

func (h *Handler) RequestCreditAssistance(w http.ResponseWriter, r *http.Request, params generated.RequestCreditAssistanceParams) {
	cmd, ok := command(w, r, params.IdempotencyKey)
	if !ok {
		return
	}
	var input model.AssistanceRequest
	if !decode(w, r, &input) {
		return
	}
	a, err := h.usecase.Request(r.Context(), cmd, input)
	if err != nil {
		writeError(w, r, err)
		return
	}
	write(w, http.StatusCreated, a.RequestVersion, a)
}

func (h *Handler) GetClientAssistance(w http.ResponseWriter, r *http.Request, id api.AssistanceId) {
	actor, ok := middleware.Client(r.Context())
	if !ok {
		problem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Требуется действительная сессия.")
		return
	}
	if !validateID(w, r, id) {
		return
	}
	a, err := h.usecase.Get(r.Context(), actor.OrgID, id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	write(w, http.StatusOK, a.RequestVersion, a)
}

func (h *Handler) ListClientAssistances(w http.ResponseWriter, r *http.Request, params generated.ListClientAssistancesParams) {
	actor, ok := middleware.Client(r.Context())
	if !ok {
		problem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Требуется действительная сессия.")
		return
	}
	items, next, err := h.usecase.List(r.Context(), actor.OrgID, params.ApplicationId, params.Limit, params.Cursor)
	if err != nil {
		writeError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpjson.Write(w, http.StatusOK, generated.ClientAssistancePage{Items: items, NextCursor: next})
}

func (h *Handler) CancelClientAssistance(w http.ResponseWriter, r *http.Request, id api.AssistanceId, params generated.CancelClientAssistanceParams) {
	cmd, ok := command(w, r, params.IdempotencyKey)
	if !ok || !validateID(w, r, id) {
		return
	}
	version, err := etag.ParseIfMatch(params.IfMatch)
	if err != nil {
		problem(w, r, http.StatusBadRequest, "INVALID_IF_MATCH", "Укажите положительную версию запроса в If-Match.")
		return
	}
	a, err := h.usecase.Cancel(r.Context(), cmd, id, version)
	if err != nil {
		writeError(w, r, err)
		return
	}
	write(w, http.StatusOK, a.RequestVersion, a)
}

func command(w http.ResponseWriter, r *http.Request, key uuid.UUID) (model.AssistanceCommand, bool) {
	actor, ok := middleware.Client(r.Context())
	if !ok {
		problem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Требуется действительная сессия.")
		return model.AssistanceCommand{}, false
	}
	if key == uuid.Nil {
		problem(w, r, http.StatusBadRequest, "INVALID_IDEMPOTENCY_KEY", "Idempotency-Key должен содержать ненулевой UUID.")
		return model.AssistanceCommand{}, false
	}
	return model.AssistanceCommand{Actor: actor, Key: key}, true
}

func validateID(w http.ResponseWriter, r *http.Request, id uuid.UUID) bool {
	if id != uuid.Nil {
		return true
	}
	problem(w, r, http.StatusBadRequest, "INVALID_ASSISTANCE_ID", "Укажите ненулевой ID сопровождения.")
	return false
}

func write(w http.ResponseWriter, status int, version int64, data any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("ETag", strconv.Quote(strconv.FormatInt(version, 10)))
	httpjson.Write(w, status, data)
}

func problem(w http.ResponseWriter, r *http.Request, status int, code, detail string) {
	w.Header().Set("Cache-Control", "no-store")
	domainerror.Write(w, domainerror.Problem(r.Context(), status, code, detail))
}
