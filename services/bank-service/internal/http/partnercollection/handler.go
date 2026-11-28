package partnercollection

import (
	"context"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/generated/origination"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/domainerror"
	auth "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/middleware/auth"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/partnerintake"
)

const noStore = "no-store"

type Handler struct{ repo *partnerintake.Repository }

func New(r *partnerintake.Repository) *Handler { return &Handler{repo: r} }

func (h *Handler) Register(router chi.Router) {
	strict := origination.NewStrictHandlerWithOptions(h, nil, origination.StrictHTTPServerOptions{ResponseErrorHandlerFunc: writeError, RequestErrorHandlerFunc: invalid})
	origination.HandlerWithOptions(strict, origination.ChiServerOptions{BaseRouter: router, ErrorHandlerFunc: invalid})
}

func invalid(w http.ResponseWriter, r *http.Request, _ error) {
	writeError(w, r, partnerintake.ErrInvalid)
}

func writeError(w http.ResponseWriter, r *http.Request, e error) {
	switch {
	case errors.Is(e, partnerintake.ErrNotFound):
		e = domainerror.NotFound("PARTNER_INTAKE_NOT_FOUND", e)
	case errors.Is(e, partnerintake.ErrInvalid):
		e = domainerror.BadRequest("INVALID_COLLECTION_ITEM", e)
	case errors.Is(e, partnerintake.ErrConflict):
		e = domainerror.Conflict("COLLECTION_CONFLICT", e)
	}
	w.Header().Set("Cache-Control", noStore)
	domainerror.Write(w, r, e)
}

func requireAnalyst(ctx context.Context) error {
	if !auth.IsAnalyst(ctx) {
		return domainerror.Forbidden("FORBIDDEN", errors.New("требуется роль аналитика"))
	}
	return nil
}

func (h *Handler) GetBankPartnerCollection(ctx context.Context, req origination.GetBankPartnerCollectionRequestObject) (origination.GetBankPartnerCollectionResponseObject, error) {
	if err := requireAnalyst(ctx); err != nil {
		return nil, err
	}
	view, err := h.repo.Get(ctx, req.ApplicationId)
	if err != nil {
		return nil, err
	}
	return origination.GetBankPartnerCollection200JSONResponse{Body: view, Headers: origination.GetBankPartnerCollection200ResponseHeaders{CacheControl: noStore}}, nil
}

func (h *Handler) ListBankPartnerIntakes(ctx context.Context, req origination.ListBankPartnerIntakesRequestObject) (origination.ListBankPartnerIntakesResponseObject, error) {
	if err := requireAnalyst(ctx); err != nil {
		return nil, err
	}
	limit, cursor := 20, ""
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	if req.Params.Cursor != nil {
		cursor = *req.Params.Cursor
	}
	p, err := h.repo.List(ctx, limit, cursor)
	if err != nil {
		return nil, err
	}
	return origination.ListBankPartnerIntakes200JSONResponse{Body: p, Headers: origination.ListBankPartnerIntakes200ResponseHeaders{CacheControl: noStore}}, nil
}

func (h *Handler) RequestPartnerCollectionItem(ctx context.Context, req origination.RequestPartnerCollectionItemRequestObject) (origination.RequestPartnerCollectionItemResponseObject, error) {
	if err := requireAnalyst(ctx); err != nil {
		return nil, err
	}
	actor, _ := auth.AnalystID(ctx)
	if req.Body == nil {
		return nil, partnerintake.ErrInvalid
	}
	t, err := h.repo.Request(ctx, req.ApplicationId, actor, req.Params.IdempotencyKey, *req.Body)
	if err != nil {
		return nil, err
	}
	return origination.RequestPartnerCollectionItem200JSONResponse{Body: t, Headers: origination.RequestPartnerCollectionItem200ResponseHeaders{CacheControl: noStore}}, nil
}
