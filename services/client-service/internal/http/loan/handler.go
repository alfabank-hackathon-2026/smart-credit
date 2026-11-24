package loan

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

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

func New(reader *loanusecase.Reader, writer *loanusecase.Writer) *Handler {
	return &Handler{reader: reader, writer: writer}
}

func (h *Handler) Register(router chi.Router) {
	credit.HandlerWithOptions(h, credit.ChiServerOptions{BaseRouter: router, ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, _ error) {
		if r.Method == http.MethodPost {
			writeError(w, r, loanusecase.ErrInvalidCommand)
			return
		}
		writeError(w, r, loanusecase.ErrInvalidPage)
	}})
}

func (h *Handler) ClientListLoans(w http.ResponseWriter, r *http.Request, params credit.ClientListLoansParams) {
	principal, ok := client(w, r)
	if !ok {
		return
	}
	var status common.LoanStatus
	if params.Status != nil {
		status = common.LoanStatus(*params.Status)
	}
	page, version, err := h.reader.List(r.Context(), principal.OrgID, status, params.Cursor, params.Limit)
	if err != nil {
		writeError(w, r, err)
		return
	}
	write(w, http.StatusOK, version, page)
}

func (h *Handler) ClientGetLoan(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	snapshot, ok := h.load(w, r, id)
	if ok {
		write(w, http.StatusOK, snapshot.Loan.Version, snapshot.Loan)
	}
}

func (h *Handler) ClientListSchedule(w http.ResponseWriter, r *http.Request, id uuid.UUID, params credit.ClientListScheduleParams) {
	readHistory(h, w, r, id, "schedule", params.Cursor, params.Limit,
		func(h model.LoanHistory) []common.ScheduleEntry { return h.Schedule },
		func(row common.ScheduleEntry) loanusecase.Position {
			return loanusecase.Position{At: row.DueDate.Time, ID: row.Id}
		})
}

func (h *Handler) ClientListTrancheRequests(w http.ResponseWriter, r *http.Request, id uuid.UUID, params credit.ClientListTrancheRequestsParams) {
	readHistory(h, w, r, id, "tranches", params.Cursor, params.Limit,
		func(h model.LoanHistory) []common.TrancheRequest { return h.Tranches },
		func(row common.TrancheRequest) loanusecase.Position {
			return loanusecase.Position{At: row.RequestedAt, ID: row.Id}
		})
}

func (h *Handler) ClientListRepayments(w http.ResponseWriter, r *http.Request, id uuid.UUID, params credit.ClientListRepaymentsParams) {
	readHistory(h, w, r, id, "repayments", params.Cursor, params.Limit,
		func(h model.LoanHistory) []common.Repayment { return h.Repayments },
		func(row common.Repayment) loanusecase.Position {
			return loanusecase.Position{At: row.RequestedAt, ID: row.Id}
		})
}

func (h *Handler) ClientListLoanTransactions(w http.ResponseWriter, r *http.Request, id uuid.UUID, params credit.ClientListLoanTransactionsParams) {
	readHistory(h, w, r, id, "transactions", params.Cursor, params.Limit,
		func(h model.LoanHistory) []common.LoanTransaction { return h.Transactions },
		func(row common.LoanTransaction) loanusecase.Position {
			return loanusecase.Position{At: row.BusinessDate.Time, ID: row.Id}
		})
}

func readHistory[T any](h *Handler, w http.ResponseWriter, r *http.Request, id uuid.UUID, resource string, token *string, limit *int, get func(model.LoanHistory) []T, position func(T) loanusecase.Position) {
	snapshot, ok := h.load(w, r, id)
	if !ok {
		return
	}
	scope := snapshot.Loan.OrgId.String() + "/" + id.String() + "/" + resource
	items, next, err := loanusecase.HistoryPage(scope, snapshot.Loan.Version, get(snapshot.History), token, limit, position)
	if err != nil {
		writeError(w, r, err)
		return
	}
	write(w, http.StatusOK, snapshot.Loan.Version, struct {
		Items      []T     `json:"items"`
		NextCursor *string `json:"next_cursor,omitempty"`
	}{Items: items, NextCursor: next})
}

func (h *Handler) load(w http.ResponseWriter, r *http.Request, id uuid.UUID) (model.LoanSnapshot, bool) {
	principal, ok := client(w, r)
	if !ok {
		return model.LoanSnapshot{}, false
	}
	snapshot, err := h.reader.Get(r.Context(), principal.OrgID, id)
	if err != nil {
		writeError(w, r, err)
		return model.LoanSnapshot{}, false
	}
	return snapshot, true
}

func client(w http.ResponseWriter, r *http.Request) (model.Principal, bool) {
	principal, ok := middleware.Client(r.Context())
	if !ok {
		domainerror.Write(w, domainerror.Problem(r.Context(), http.StatusUnauthorized, "UNAUTHORIZED", "Требуется действительная сессия."))
	}
	return principal, ok
}

func write(w http.ResponseWriter, status int, version int64, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("ETag", strconv.Quote(strconv.FormatInt(version, 10)))
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	ctx := r.Context()
	switch {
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
