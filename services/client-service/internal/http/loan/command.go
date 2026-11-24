package loan

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	credit "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/generated/credit"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/domainerror"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/etag"
	loanusecase "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/loan"
)

func (h *Handler) RequestLoanTranche(w http.ResponseWriter, r *http.Request, id uuid.UUID, params credit.RequestLoanTrancheParams) {
	body, ok := decodeCommandBody[credit.RequestLoanTrancheJSONRequestBody](w, r)
	if !ok {
		return
	}
	h.requestLoan(w, r, params.IfMatch, loanusecase.Command{
		LoanID: id, IdempotencyKey: params.IdempotencyKey, Operation: loanusecase.TrancheCommand, Amount: body.Amount,
	})
}

func (h *Handler) RequestLoanRepayment(w http.ResponseWriter, r *http.Request, id uuid.UUID, params credit.RequestLoanRepaymentParams) {
	body, ok := decodeCommandBody[credit.RequestLoanRepaymentJSONRequestBody](w, r)
	if !ok {
		return
	}
	h.requestLoan(w, r, params.IfMatch, loanusecase.Command{
		LoanID: id, IdempotencyKey: params.IdempotencyKey, Operation: loanusecase.RepaymentCommand, Amount: body.Amount,
		RepaymentKind: common.RepaymentKind(body.Kind),
	})
}

func (h *Handler) requestLoan(w http.ResponseWriter, r *http.Request, ifMatch string, command loanusecase.Command) {
	principal, ok := client(w, r)
	if !ok {
		return
	}
	version, err := etag.ParseIfMatch(ifMatch)
	if err != nil {
		writeError(w, r, loanusecase.ErrInvalidCommand)
		return
	}
	command.OrgID = principal.OrgID
	command.ExpectedVersion = version
	command.CorrelationID = domainerror.TraceID(r.Context())
	accepted, err := h.writer.Request(r.Context(), command)
	if err != nil {
		writeError(w, r, err)
		return
	}
	write(w, http.StatusAccepted, accepted.Version, accepted.Body)
}

func decodeCommandBody[T any](w http.ResponseWriter, r *http.Request) (*T, bool) {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	var body *T
	if err := decoder.Decode(&body); err != nil || body == nil || !errors.Is(decoder.Decode(new(any)), io.EOF) {
		writeError(w, r, loanusecase.ErrInvalidCommand)
		return nil, false
	}
	return body, true
}
