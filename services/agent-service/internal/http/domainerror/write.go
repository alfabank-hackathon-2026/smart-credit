package domainerror

import (
	"errors"
	"net/http"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
)

var ErrNotImplemented = errors.New("assignment API is not implemented")

func Write(w http.ResponseWriter, _ *http.Request, err error) {
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case errors.Is(err, domain.ErrAssignmentNotFound):
		httpjson.Problem(w, http.StatusNotFound, "ASSIGNMENT_NOT_FOUND")
	case errors.Is(err, domain.ErrInvalidAssignmentQuery):
		httpjson.Problem(w, http.StatusBadRequest, "INVALID_REQUEST_PARAMETER")
	case errors.Is(err, domain.ErrAssignmentAccessUnavailable):
		httpjson.Problem(w, http.StatusServiceUnavailable, "ACCESS_CHECK_UNAVAILABLE")
	case errors.Is(err, ErrNotImplemented):
		httpjson.Problem(w, http.StatusNotImplemented, "NOT_IMPLEMENTED")
	default:
		httpjson.Problem(w, http.StatusInternalServerError, "INTERNAL_ERROR")
	}
}
