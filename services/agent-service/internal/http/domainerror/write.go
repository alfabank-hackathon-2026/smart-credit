package domainerror

import (
	"errors"
	"net/http"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
)

var ErrNotImplemented = errors.New("assignment API is not implemented")

func Write(w http.ResponseWriter, _ *http.Request, err error) {
	if errors.Is(err, ErrNotImplemented) {
		httpjson.Problem(w, http.StatusNotImplemented, "NOT_IMPLEMENTED")
		return
	}

	httpjson.Problem(w, http.StatusInternalServerError, "INTERNAL_ERROR")
}
