package domainerror

import (
	"errors"
	"net/http"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
)

func Write(w http.ResponseWriter, r *http.Request, err error) {
	telemetry.RecordHTTPError(r.Context(), err)
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case errors.Is(err, domain.ErrAssignmentNotFound):
		httpjson.Problem(w, http.StatusNotFound, "ASSIGNMENT_NOT_FOUND")
	case errors.Is(err, domain.ErrInvalidAssignmentQuery):
		httpjson.Problem(w, http.StatusBadRequest, "INVALID_REQUEST_PARAMETER")
	case errors.Is(err, domain.ErrAssignmentAccessUnavailable):
		httpjson.Problem(w, http.StatusServiceUnavailable, "ACCESS_CHECK_UNAVAILABLE")
	case errors.Is(err, domain.ErrInvalidAssignmentCommand):
		httpjson.Problem(w, http.StatusBadRequest, "INVALID_REQUEST_PARAMETER")
	case errors.Is(err, domain.ErrAssignmentVersionConflict):
		httpjson.Problem(w, http.StatusConflict, "VERSION_CONFLICT")
	case errors.Is(err, domain.ErrAssignmentStateConflict):
		httpjson.Problem(w, http.StatusConflict, "ASSIGNMENT_STATE_CONFLICT")
	case errors.Is(err, domain.ErrOfferExpired):
		httpjson.Problem(w, http.StatusConflict, "OFFER_EXPIRED")
	case errors.Is(err, domain.ErrRequestClosed):
		httpjson.Problem(w, http.StatusConflict, "REQUEST_CLOSED")
	case errors.Is(err, domain.ErrScopeChanged):
		httpjson.Problem(w, http.StatusConflict, "SCOPE_CHANGED")
	case errors.Is(err, domain.ErrIdempotencyConflict):
		httpjson.Problem(w, http.StatusConflict, "IDEMPOTENCY_CONFLICT")
	case errors.Is(err, domain.ErrAssignmentCommandUnavailable):
		httpjson.Problem(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
	default:
		httpjson.Problem(w, http.StatusInternalServerError, "INTERNAL_ERROR")
	}
}
