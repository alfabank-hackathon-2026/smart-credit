package loan

import (
	"context"
	"encoding/json"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	credit "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/generated/credit"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/domainerror"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/etag"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/middleware"
	loanusecase "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/loan"
)

func (h *Handler) RequestLoanTranche(ctx context.Context, request credit.RequestLoanTrancheRequestObject) (credit.RequestLoanTrancheResponseObject, error) {
	if request.Body == nil {
		return nil, loanusecase.ErrInvalidCommand
	}
	accepted, err := h.requestLoan(ctx, request.Params.IfMatch, loanusecase.Command{LoanID: request.LoanId, IdempotencyKey: request.Params.IdempotencyKey, Operation: loanusecase.TrancheCommand, Amount: request.Body.Amount})
	if err != nil {
		return nil, err
	}
	var body common.TrancheRequest
	if err := json.Unmarshal(accepted.Body, &body); err != nil {
		return nil, err
	}
	return credit.RequestLoanTranche202JSONResponse{Body: body, Headers: credit.RequestLoanTranche202ResponseHeaders{ETag: versionETag(accepted.Version)}}, nil
}

func (h *Handler) RequestLoanRepayment(ctx context.Context, request credit.RequestLoanRepaymentRequestObject) (credit.RequestLoanRepaymentResponseObject, error) {
	if request.Body == nil {
		return nil, loanusecase.ErrInvalidCommand
	}
	accepted, err := h.requestLoan(ctx, request.Params.IfMatch, loanusecase.Command{LoanID: request.LoanId, IdempotencyKey: request.Params.IdempotencyKey, Operation: loanusecase.RepaymentCommand, Amount: request.Body.Amount, RepaymentKind: common.RepaymentKind(request.Body.Kind)})
	if err != nil {
		return nil, err
	}
	var body common.Repayment
	if err := json.Unmarshal(accepted.Body, &body); err != nil {
		return nil, err
	}
	return credit.RequestLoanRepayment202JSONResponse{Body: body, Headers: credit.RequestLoanRepayment202ResponseHeaders{ETag: versionETag(accepted.Version)}}, nil
}

func (h *Handler) requestLoan(ctx context.Context, ifMatch string, command loanusecase.Command) (loanusecase.Accepted, error) {
	principal, ok := middleware.Client(ctx)
	if !ok {
		return loanusecase.Accepted{}, errUnauthorized
	}
	version, err := etag.ParseIfMatch(ifMatch)
	if err != nil {
		return loanusecase.Accepted{}, loanusecase.ErrInvalidCommand
	}
	command.OrgID = principal.OrgID
	command.ExpectedVersion = version
	command.CorrelationID = domainerror.TraceID(ctx)
	return h.writer.Request(ctx, command)
}
