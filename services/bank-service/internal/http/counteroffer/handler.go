// Package counterofferhandler exposes bank-only counteroffer operations.
package counterofferhandler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	core "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/counteroffer"
	api "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/generated/counteroffer"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/domainerror"
	auth "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/middleware/auth"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/decide"
)

type Replacer interface {
	ReplaceCounteroffer(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, int64, partner.CounterofferReplacement) (partner.BankCounterofferReview, error)
}

type Transactions interface {
	WithinTransaction(context.Context, func(context.Context) error) error
}

type Handler struct {
	get          func(context.Context, uuid.UUID) (partner.BankCounterofferReview, error)
	transactions Transactions
	replacer     Replacer
	enabled      bool
}

func New(db transaction.Queryer, tx Transactions, replacer Replacer, enabled bool) *Handler {
	return &Handler{get: func(ctx context.Context, app uuid.UUID) (partner.BankCounterofferReview, error) {
		return core.Get(ctx, db, app)
	}, transactions: tx, replacer: replacer, enabled: enabled}
}

func (h *Handler) Register(router chi.Router) {
	strict := api.NewStrictHandlerWithOptions(h, nil, api.StrictHTTPServerOptions{RequestErrorHandlerFunc: invalid, ResponseErrorHandlerFunc: writeError})
	api.HandlerWithOptions(strict, api.ChiServerOptions{BaseRouter: router, ErrorHandlerFunc: invalid})
}

func invalid(w http.ResponseWriter, r *http.Request, _ error) {
	writeError(w, r, domainerror.BadRequest("INVALID_REQUEST", errors.New("некорректный запрос согласования")))
}

func mapError(err error) error {
	switch {
	case errors.Is(err, core.ErrNotFound):
		return domainerror.NotFound("NOT_FOUND", err)
	case errors.Is(err, core.ErrForbidden), errors.Is(err, decide.ErrForbidden):
		return domainerror.Forbidden("CASE_NOT_ASSIGNED", err)
	case errors.Is(err, core.ErrVersion):
		return domainerror.Conflict("COUNTEROFFER_VERSION_CONFLICT", err)
	case errors.Is(err, core.ErrState), errors.Is(err, decide.ErrConflict):
		return domainerror.Conflict("COUNTEROFFER_STATE_CONFLICT", err)
	case errors.Is(err, core.ErrIdempotency), errors.Is(err, decide.ErrIdempotencyConflict):
		return domainerror.Conflict("IDEMPOTENCY_CONFLICT", err)
	case errors.Is(err, core.ErrInvalid):
		return domainerror.BadRequest("INVALID_REQUEST", err)
	case errors.Is(err, decide.ErrValidation):
		return domainerror.Unprocessable("INVALID_COUNTEROFFER", err)
	default:
		return err
	}
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	w.Header().Set("Cache-Control", "no-store")
	domainerror.Write(w, r, mapError(err))
}

func requireAnalyst(ctx context.Context) error {
	if !auth.IsAnalyst(ctx) {
		return domainerror.Forbidden("FORBIDDEN", errors.New("требуется роль аналитика"))
	}
	if _, ok := auth.AnalystID(ctx); !ok {
		return domainerror.Forbidden("FORBIDDEN", errors.New("требуется подтверждённый аналитик"))
	}
	return nil
}

func (h *Handler) GetBankCounterofferReview(ctx context.Context, req api.GetBankCounterofferReviewRequestObject) (api.GetBankCounterofferReviewResponseObject, error) {
	if err := requireAnalyst(ctx); err != nil {
		return nil, err
	}
	if req.ApplicationId == uuid.Nil {
		return nil, core.ErrInvalid
	}
	view, err := h.get(ctx, req.ApplicationId)
	if err != nil {
		return nil, err
	}
	return api.GetBankCounterofferReview200JSONResponse{Body: view, Headers: api.GetBankCounterofferReview200ResponseHeaders{CacheControl: "no-store", ETag: fmt.Sprintf("\"%d\"", view.Review.Version)}}, nil
}

func reviewVersion(etag string) (int64, error) {
	if len(etag) < 3 || etag[0] != '"' || etag[len(etag)-1] != '"' {
		return 0, core.ErrInvalid
	}
	for _, digit := range etag[1 : len(etag)-1] {
		if digit < '0' || digit > '9' {
			return 0, core.ErrInvalid
		}
	}
	n, err := strconv.ParseInt(etag[1:len(etag)-1], 10, 64)
	if err != nil || n < 1 {
		return 0, core.ErrInvalid
	}
	return n, nil
}

func validText(s string, min, max int) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, '\x00') && utf8.RuneCountInString(s) <= max && utf8.RuneCountInString(strings.TrimSpace(s)) >= min
}

func (h *Handler) ReplaceBankCounterofferRevision(ctx context.Context, req api.ReplaceBankCounterofferRevisionRequestObject) (api.ReplaceBankCounterofferRevisionResponseObject, error) {
	if err := requireAnalyst(ctx); err != nil {
		return nil, err
	}
	if !h.enabled {
		return nil, &domainerror.Error{Status: http.StatusServiceUnavailable, Code: "COUNTEROFFER_ACCESS_UNAVAILABLE", Title: "Согласование пока недоступно", Detail: "Банковский процесс согласования ещё не включён."}
	}
	version, err := reviewVersion(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	if req.ApplicationId == uuid.Nil || req.Params.IdempotencyKey == uuid.Nil || req.Body == nil {
		return nil, core.ErrInvalid
	}
	b := req.Body
	if b.NegotiationId == uuid.Nil || b.ProposalVersion < 1 || !validText(b.BankExplanation, 1, 2000) || b.InternalComment != nil && !validText(*b.InternalComment, 1, 4000) {
		return nil, core.ErrInvalid
	}
	if b.Offer.ProductId == uuid.Nil || b.Offer.Amount.Currency != "RUB" || b.Offer.Amount.AmountKopecks < 1 || b.Offer.TermMonths < 1 || b.Offer.RateBps < 0 {
		return nil, core.ErrInvalid
	}
	actor, _ := auth.AnalystID(ctx)
	var view partner.BankCounterofferReview
	err = h.transactions.WithinTransaction(ctx, func(ctx context.Context) error {
		var e error
		view, e = h.replacer.ReplaceCounteroffer(ctx, req.ApplicationId, actor, req.Params.IdempotencyKey, version, *b)
		return e
	})
	if err != nil {
		return nil, err
	}
	return api.ReplaceBankCounterofferRevision200JSONResponse{Body: view, Headers: api.ReplaceBankCounterofferRevision200ResponseHeaders{CacheControl: "no-store", ETag: fmt.Sprintf("\"%d\"", view.Review.Version)}}, nil
}
