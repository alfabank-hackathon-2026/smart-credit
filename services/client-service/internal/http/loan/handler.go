package loan

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	credit "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/generated/credit"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/domainerror"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/middleware"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	loanusecase "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/loan"
)

type Handler struct {
	reader *loanusecase.Reader
	writer *loanusecase.Writer
}

var (
	_               credit.StrictServerInterface = (*Handler)(nil)
	errUnauthorized                              = errors.New("client session required")
)

func New(reader *loanusecase.Reader, writer *loanusecase.Writer) *Handler {
	return &Handler{reader: reader, writer: writer}
}

func (h *Handler) Register(router chi.Router) {
	requestError := func(w http.ResponseWriter, r *http.Request, _ error) {
		if r.Method == http.MethodPost {
			writeError(w, r, loanusecase.ErrInvalidCommand)
			return
		}
		writeError(w, r, loanusecase.ErrInvalidPage)
	}
	strict := credit.NewStrictHandlerWithOptions(h, nil, credit.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: requestError, ResponseErrorHandlerFunc: writeError,
	})
	// Validate the bounded command body before the generated decoder so unknown
	// fields, null and trailing JSON remain contract errors.
	router.Group(func(router chi.Router) {
		router.Use(validateCommandJSON)
		credit.HandlerWithOptions(strict, credit.ChiServerOptions{BaseRouter: router, ErrorHandlerFunc: requestError})
	})
}

func validateCommandJSON(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
			if err != nil {
				writeError(w, r, loanusecase.ErrInvalidCommand)
				return
			}
			var body any = &credit.RequestLoanRepaymentJSONRequestBody{}
			if strings.HasSuffix(r.URL.Path, "/tranche-requests") {
				body = &credit.RequestLoanTrancheJSONRequestBody{}
			}
			if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
				writeError(w, r, loanusecase.ErrInvalidCommand)
				return
			}

			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(body); err != nil || !errors.Is(decoder.Decode(new(any)), io.EOF) {
				writeError(w, r, loanusecase.ErrInvalidCommand)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(raw))
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Handler) ClientListLoans(ctx context.Context, request credit.ClientListLoansRequestObject) (credit.ClientListLoansResponseObject, error) {
	principal, ok := middleware.Client(ctx)
	if !ok {
		return nil, errUnauthorized
	}
	var status common.LoanStatus
	if request.Params.Status != nil {
		status = common.LoanStatus(*request.Params.Status)
	}
	page, version, err := h.reader.List(ctx, principal.OrgID, status, request.Params.Cursor, request.Params.Limit)
	if err != nil {
		return nil, err
	}
	return credit.ClientListLoans200JSONResponse{Body: page, Headers: credit.ClientListLoans200ResponseHeaders{ETag: versionETag(version)}}, nil
}

func (h *Handler) ClientGetLoan(ctx context.Context, request credit.ClientGetLoanRequestObject) (credit.ClientGetLoanResponseObject, error) {
	snapshot, err := h.load(ctx, request.LoanId)
	if err != nil {
		return nil, err
	}
	return credit.ClientGetLoan200JSONResponse{Body: snapshot.Loan, Headers: credit.ClientGetLoan200ResponseHeaders{ETag: versionETag(snapshot.Loan.Version)}}, nil
}

func (h *Handler) load(ctx context.Context, id uuid.UUID) (model.LoanSnapshot, error) {
	principal, ok := middleware.Client(ctx)
	if !ok {
		return model.LoanSnapshot{}, errUnauthorized
	}
	return h.reader.Get(ctx, principal.OrgID, id)
}

func historyPage[T any](snapshot model.LoanSnapshot, resource string, token *string, limit *int, rows []T, position func(T) loanusecase.Position) ([]T, *string, error) {
	scope := snapshot.Loan.OrgId.String() + "/" + snapshot.Loan.Id.String() + "/" + resource
	return loanusecase.HistoryPage(scope, snapshot.Loan.Version, rows, token, limit, position)
}

func versionETag(version int64) *string {
	value := strconv.Quote(strconv.FormatInt(version, 10))
	return &value
}

func (h *Handler) ClientListSchedule(ctx context.Context, request credit.ClientListScheduleRequestObject) (credit.ClientListScheduleResponseObject, error) {
	snapshot, err := h.load(ctx, request.LoanId)
	if err != nil {
		return nil, err
	}
	items, next, err := historyPage(snapshot, "schedule", request.Params.Cursor, request.Params.Limit, snapshot.History.Schedule, func(row common.ScheduleEntry) loanusecase.Position {
		return loanusecase.Position{At: row.DueDate.Time, ID: row.Id}
	})
	if err != nil {
		return nil, err
	}
	return credit.ClientListSchedule200JSONResponse{Body: common.SchedulePage{Items: items, NextCursor: next}, Headers: credit.ClientListSchedule200ResponseHeaders{ETag: versionETag(snapshot.Loan.Version)}}, nil
}

func (h *Handler) ClientListTrancheRequests(ctx context.Context, request credit.ClientListTrancheRequestsRequestObject) (credit.ClientListTrancheRequestsResponseObject, error) {
	snapshot, err := h.load(ctx, request.LoanId)
	if err != nil {
		return nil, err
	}
	items, next, err := historyPage(snapshot, "tranches", request.Params.Cursor, request.Params.Limit, snapshot.History.Tranches, func(row common.TrancheRequest) loanusecase.Position {
		return loanusecase.Position{At: row.RequestedAt, ID: row.Id}
	})
	if err != nil {
		return nil, err
	}
	return credit.ClientListTrancheRequests200JSONResponse{Body: common.TrancheRequestPage{Items: items, NextCursor: next}, Headers: credit.ClientListTrancheRequests200ResponseHeaders{ETag: versionETag(snapshot.Loan.Version)}}, nil
}

func (h *Handler) ClientListRepayments(ctx context.Context, request credit.ClientListRepaymentsRequestObject) (credit.ClientListRepaymentsResponseObject, error) {
	snapshot, err := h.load(ctx, request.LoanId)
	if err != nil {
		return nil, err
	}
	items, next, err := historyPage(snapshot, "repayments", request.Params.Cursor, request.Params.Limit, snapshot.History.Repayments, func(row common.Repayment) loanusecase.Position {
		return loanusecase.Position{At: row.RequestedAt, ID: row.Id}
	})
	if err != nil {
		return nil, err
	}
	return credit.ClientListRepayments200JSONResponse{Body: common.RepaymentPage{Items: items, NextCursor: next}, Headers: credit.ClientListRepayments200ResponseHeaders{ETag: versionETag(snapshot.Loan.Version)}}, nil
}

func (h *Handler) ClientListLoanTransactions(ctx context.Context, request credit.ClientListLoanTransactionsRequestObject) (credit.ClientListLoanTransactionsResponseObject, error) {
	snapshot, err := h.load(ctx, request.LoanId)
	if err != nil {
		return nil, err
	}
	items, next, err := historyPage(snapshot, "transactions", request.Params.Cursor, request.Params.Limit, snapshot.History.Transactions, func(row common.LoanTransaction) loanusecase.Position {
		return loanusecase.Position{At: row.BusinessDate.Time, ID: row.Id}
	})
	if err != nil {
		return nil, err
	}
	return credit.ClientListLoanTransactions200JSONResponse{Body: common.LoanTransactionPage{Items: items, NextCursor: next}, Headers: credit.ClientListLoanTransactions200ResponseHeaders{ETag: versionETag(snapshot.Loan.Version)}}, nil
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	ctx := r.Context()
	switch {
	case errors.Is(err, errUnauthorized):
		domainerror.Write(w, domainerror.Problem(ctx, http.StatusUnauthorized, "UNAUTHORIZED", "Требуется действительная сессия."))
	case errors.Is(err, loanusecase.ErrNotFound):
		domainerror.Write(w, domainerror.Problem(ctx, http.StatusNotFound, "LOAN_NOT_FOUND", "Кредит не найден."))
	case errors.Is(err, loanusecase.ErrSnapshotGone):
		domainerror.Write(w, domainerror.Problem(ctx, http.StatusConflict, "LOAN_SNAPSHOT_CHANGED", "Данные обновились. Начните просмотр с первой страницы."))
	case errors.Is(err, loanusecase.ErrInvalidPage):
		domainerror.Write(w, domainerror.Problem(ctx, http.StatusBadRequest, "BAD_REQUEST", "Некорректный идентификатор, фильтр или параметры страницы."))
	case errors.Is(err, loanusecase.ErrInvalidCommand):
		domainerror.Write(w, domainerror.Problem(ctx, http.StatusBadRequest, "INVALID_LOAN_COMMAND", "Проверьте тело запроса, идентификаторы и заголовки Idempotency-Key и If-Match."))
	case errors.Is(err, loanusecase.ErrVersionConflict):
		domainerror.Write(w, domainerror.Problem(ctx, http.StatusConflict, "LOAN_VERSION_CONFLICT", "Кредит уже изменился. Обновите карточку и повторите запрос."))
	case errors.Is(err, loanusecase.ErrStateConflict):
		domainerror.Write(w, domainerror.Problem(ctx, http.StatusConflict, "LOAN_STATE_CONFLICT", "Операция недоступна в текущем состоянии кредита."))
	case errors.Is(err, loanusecase.ErrInvalidAmount):
		domainerror.Write(w, domainerror.Problem(ctx, http.StatusUnprocessableEntity, "INVALID_LOAN_AMOUNT", "Укажите положительную сумму в копейках RUB."))
	case errors.Is(err, loanusecase.ErrRepaymentKind):
		domainerror.Write(w, domainerror.Problem(ctx, http.StatusUnprocessableEntity, "INVALID_REPAYMENT_KIND", "Выберите вид погашения."))
	case errors.Is(err, loanusecase.ErrDrawdownExpired):
		domainerror.Write(w, domainerror.Problem(ctx, http.StatusUnprocessableEntity, "DRAWDOWN_EXPIRED", "Срок выборки по кредитной линии истёк."))
	case errors.Is(err, loanusecase.ErrAvailableLimit):
		domainerror.Write(w, domainerror.Problem(ctx, http.StatusUnprocessableEntity, "TRANCHE_LIMIT_EXCEEDED", "Сумма транша превышает доступный лимит."))
	default:
		domainerror.Write(w, domainerror.Map(ctx, err))
	}
}
