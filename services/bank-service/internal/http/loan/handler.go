package loanhandler

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	common "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
	generated "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/generated/credit"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/domainerror"
	auth "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/middleware/auth"
	servicing "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/loan"
)

type UseCase interface {
	Get(context.Context, uuid.UUID) (*domain.State, error)
	List(context.Context) ([]domain.Loan, error)
	Decide(context.Context, servicing.Decision) (servicing.Result, error)
	Review(context.Context, servicing.SecurityReview) (servicing.Result, error)
}
type Handler struct{ useCase UseCase }

func New(u UseCase) *Handler { return &Handler{useCase: u} }
func (h *Handler) Wrap(next http.Handler) http.Handler {
	router := chi.NewRouter()
	strict := generated.NewStrictHandlerWithOptions(h, nil, generated.StrictHTTPServerOptions{RequestErrorHandlerFunc: requestError, ResponseErrorHandlerFunc: writeError})
	loans := generated.HandlerWithOptions(strict, generated.ChiServerOptions{BaseRouter: router, ErrorHandlerFunc: requestError})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/backoffice/loans") || strings.HasPrefix(r.URL.Path, "/backoffice/applications/") && strings.Contains(r.URL.Path, "/securities/") {
			if _, ok := auth.AnalystID(r.Context()); !ok {
				domainerror.Write(w, r, domainerror.Forbidden("EMPLOYEE_REQUIRED", errors.New("требуется сотрудник банка")))
				return
			}
			loans.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func mapError(err error) error {
	var rule *domain.Error
	if errors.As(err, &rule) {
		return &domainerror.Error{Status: rule.Status, Code: rule.Code, Title: http.StatusText(rule.Status), Detail: rule.Message}
	}
	return err
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	domainerror.Write(w, r, mapError(err))
}
func etag(v int64) *string { s := fmt.Sprintf("\"%d\"", v); return &s }
func version(v string) (int64, error) {
	if len(v) < 3 || v[0] != '"' || v[len(v)-1] != '"' {
		return 0, domainerror.BadRequest("INVALID_IF_MATCH", errors.New("ожидается версия в двойных кавычках"))
	}
	for _, c := range v[1 : len(v)-1] {
		if c < '0' || c > '9' {
			return 0, domainerror.BadRequest("INVALID_IF_MATCH", errors.New("некорректная версия"))
		}
	}
	n, e := strconv.ParseInt(v[1:len(v)-1], 10, 64)
	if e != nil || n < 1 || n > domain.MaxMoney {
		return 0, domainerror.BadRequest("INVALID_IF_MATCH", errors.New("некорректная версия"))
	}
	return n, nil
}

func convert[T any](value any) (T, error) {
	var out T
	b, e := json.Marshal(value)
	if e == nil {
		e = json.Unmarshal(b, &out)
	}
	return out, e
}

func decode[T any](body []byte) (T, error) { var out T; e := json.Unmarshal(body, &out); return out, e }

func authorized(ctx context.Context) error {
	if _, ok := auth.AnalystID(ctx); !ok {
		return domainerror.Forbidden("EMPLOYEE_REQUIRED", errors.New("требуется сотрудник банка"))
	}
	return nil
}

func (h *Handler) BankGetLoan(ctx context.Context, r generated.BankGetLoanRequestObject) (generated.BankGetLoanResponseObject, error) {
	if e := authorized(ctx); e != nil {
		return nil, e
	}
	s, e := h.useCase.Get(ctx, r.LoanId)
	if e != nil {
		return nil, mapError(e)
	}
	body, e := convert[common.Loan](s.Loan)
	if e != nil {
		return nil, e
	}
	return generated.BankGetLoan200JSONResponse{Body: body, Headers: generated.BankGetLoan200ResponseHeaders{ETag: etag(s.Loan.Version)}}, nil
}

type cursor struct {
	Scope, Snapshot string
	Offset          int
}

func page[T any](items []T, scope string, v int64, c *string, limit *int) (map[string]any, error) {
	count := 20
	if limit != nil {
		count = *limit
	}
	if count < 1 || count > 100 {
		return nil, domainerror.BadRequest("INVALID_LIMIT", errors.New("limit должен быть от 1 до 100"))
	}
	b, e := json.Marshal(struct {
		Version int64
		Items   []T
	}{v, items})
	if e != nil {
		return nil, e
	}
	hash := sha256.Sum256(b)
	snapshot := hex.EncodeToString(hash[:])
	offset := 0
	if c != nil {
		raw, err := base64.RawURLEncoding.DecodeString(*c)
		if err != nil {
			return nil, domainerror.BadRequest("INVALID_CURSOR", err)
		}
		var old cursor
		if err = json.Unmarshal(raw, &old); err != nil || old.Scope != scope || old.Offset < 0 {
			return nil, domainerror.BadRequest("INVALID_CURSOR", errors.New("некорректный курсор"))
		}
		if old.Snapshot != snapshot {
			return nil, domainerror.Conflict("SNAPSHOT_CHANGED", errors.New("снимок изменился; начните чтение заново"))
		}
		if old.Offset > len(items) {
			return nil, domainerror.BadRequest("INVALID_CURSOR", errors.New("некорректный курсор"))
		}
		offset = old.Offset
	}
	end := min(offset+count, len(items))
	out := map[string]any{"items": items[offset:end]}
	if end < len(items) {
		raw, err := json.Marshal(cursor{scope, snapshot, end})
		if err != nil {
			return nil, err
		}
		out["next_cursor"] = base64.RawURLEncoding.EncodeToString(raw)
	}
	return out, nil
}

func (h *Handler) BankListLoans(ctx context.Context, r generated.BankListLoansRequestObject) (generated.BankListLoansResponseObject, error) {
	if e := authorized(ctx); e != nil {
		return nil, e
	}
	items, e := h.useCase.List(ctx)
	if e != nil {
		return nil, e
	}
	scope := "portfolio"
	if r.Params.Status != nil {
		if !r.Params.Status.Valid() {
			return nil, domainerror.BadRequest("INVALID_STATUS", errors.New("неизвестный статус"))
		}
		scope += ":" + string(*r.Params.Status)
		filtered := []domain.Loan{}
		for _, l := range items {
			if l.Status == string(*r.Params.Status) {
				filtered = append(filtered, l)
			}
		}
		items = filtered
	}
	p, e := page(items, scope, 0, r.Params.Cursor, r.Params.Limit)
	if e != nil {
		return nil, e
	}
	body, e := convert[common.LoanPage](p)
	if e != nil {
		return nil, e
	}
	return generated.BankListLoans200JSONResponse{Body: body}, nil
}

func (h *Handler) history(ctx context.Context, id uuid.UUID) (*domain.State, error) {
	if e := authorized(ctx); e != nil {
		return nil, e
	}
	s, e := h.useCase.Get(ctx, id)
	return s, mapError(e)
}

func (h *Handler) BankListSchedule(ctx context.Context, r generated.BankListScheduleRequestObject) (generated.BankListScheduleResponseObject, error) {
	s, e := h.history(ctx, r.LoanId)
	if e != nil {
		return nil, e
	}
	sort.Slice(s.Schedule, func(i, j int) bool {
		a, b := s.Schedule[i], s.Schedule[j]
		if a.Due == b.Due {
			return a.ID.String() < b.ID.String()
		}
		return a.Due < b.Due
	})
	p, e := page(s.Schedule, r.LoanId.String()+":schedule", s.Loan.Version, r.Params.Cursor, r.Params.Limit)
	if e != nil {
		return nil, e
	}
	body, e := convert[common.SchedulePage](p)
	if e != nil {
		return nil, e
	}
	return generated.BankListSchedule200JSONResponse{Body: body, Headers: generated.BankListSchedule200ResponseHeaders{ETag: etag(s.Loan.Version)}}, nil
}

func sortRequests(items []domain.Request) {
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.RequestedAt.Equal(b.RequestedAt) {
			return a.ID.String() < b.ID.String()
		}
		return a.RequestedAt.Before(b.RequestedAt)
	})
}

func (h *Handler) BankListTrancheRequests(ctx context.Context, r generated.BankListTrancheRequestsRequestObject) (generated.BankListTrancheRequestsResponseObject, error) {
	s, e := h.history(ctx, r.LoanId)
	if e != nil {
		return nil, e
	}
	sortRequests(s.Tranches)
	p, e := page(s.Tranches, r.LoanId.String()+":tranches", s.Loan.Version, r.Params.Cursor, r.Params.Limit)
	if e != nil {
		return nil, e
	}
	body, e := convert[common.TrancheRequestPage](p)
	if e != nil {
		return nil, e
	}
	return generated.BankListTrancheRequests200JSONResponse{Body: body, Headers: generated.BankListTrancheRequests200ResponseHeaders{ETag: etag(s.Loan.Version)}}, nil
}

func (h *Handler) BankListRepayments(ctx context.Context, r generated.BankListRepaymentsRequestObject) (generated.BankListRepaymentsResponseObject, error) {
	s, e := h.history(ctx, r.LoanId)
	if e != nil {
		return nil, e
	}
	sortRequests(s.Repayments)
	p, e := page(s.Repayments, r.LoanId.String()+":repayments", s.Loan.Version, r.Params.Cursor, r.Params.Limit)
	if e != nil {
		return nil, e
	}
	body, e := convert[common.RepaymentPage](p)
	if e != nil {
		return nil, e
	}
	return generated.BankListRepayments200JSONResponse{Body: body, Headers: generated.BankListRepayments200ResponseHeaders{ETag: etag(s.Loan.Version)}}, nil
}

func (h *Handler) BankListLoanTransactions(ctx context.Context, r generated.BankListLoanTransactionsRequestObject) (generated.BankListLoanTransactionsResponseObject, error) {
	s, e := h.history(ctx, r.LoanId)
	if e != nil {
		return nil, e
	}
	sort.Slice(s.Transactions, func(i, j int) bool {
		a, b := s.Transactions[i], s.Transactions[j]
		if a.PostedAt.Equal(b.PostedAt) {
			return a.ID.String() < b.ID.String()
		}
		return a.PostedAt.Before(b.PostedAt)
	})
	p, e := page(s.Transactions, r.LoanId.String()+":transactions", s.Loan.Version, r.Params.Cursor, r.Params.Limit)
	if e != nil {
		return nil, e
	}
	body, e := convert[common.LoanTransactionPage](p)
	if e != nil {
		return nil, e
	}
	return generated.BankListLoanTransactions200JSONResponse{Body: body, Headers: generated.BankListLoanTransactions200ResponseHeaders{ETag: etag(s.Loan.Version)}}, nil
}

func (h *Handler) DecideLoanTranche(ctx context.Context, r generated.DecideLoanTrancheRequestObject) (generated.DecideLoanTrancheResponseObject, error) {
	if e := authorized(ctx); e != nil {
		return nil, e
	}
	if r.Body == nil {
		return nil, domainerror.BadRequest("BODY_REQUIRED", errors.New("требуется тело"))
	}
	v, e := version(r.Params.IfMatch)
	if e != nil {
		return nil, e
	}
	actor, _ := auth.AnalystID(ctx)
	reason := ""
	if r.Body.PublicReason != nil {
		reason = *r.Body.PublicReason
	}
	result, e := h.useCase.Decide(ctx, servicing.Decision{LoanID: r.LoanId, RequestID: r.RequestId, ActorID: actor, Key: r.Params.IdempotencyKey, Expected: v, Operation: domain.KindTranche, Outcome: string(r.Body.Outcome), Reason: reason})
	if e != nil {
		return nil, mapError(e)
	}
	body, e := decode[common.TrancheRequest](result.Body)
	if e != nil {
		return nil, e
	}
	return generated.DecideLoanTranche200JSONResponse{Body: body, Headers: generated.DecideLoanTranche200ResponseHeaders{ETag: etag(result.Version)}}, nil
}

func (h *Handler) DecideLoanRepayment(ctx context.Context, r generated.DecideLoanRepaymentRequestObject) (generated.DecideLoanRepaymentResponseObject, error) {
	if e := authorized(ctx); e != nil {
		return nil, e
	}
	if r.Body == nil {
		return nil, domainerror.BadRequest("BODY_REQUIRED", errors.New("требуется тело"))
	}
	v, e := version(r.Params.IfMatch)
	if e != nil {
		return nil, e
	}
	actor, _ := auth.AnalystID(ctx)
	reason := ""
	if r.Body.PublicReason != nil {
		reason = *r.Body.PublicReason
	}
	result, e := h.useCase.Decide(ctx, servicing.Decision{LoanID: r.LoanId, RequestID: r.RequestId, ActorID: actor, Key: r.Params.IdempotencyKey, Expected: v, Operation: domain.KindRepayment, Outcome: string(r.Body.Outcome), Reason: reason})
	if e != nil {
		return nil, mapError(e)
	}
	body, e := decode[common.Repayment](result.Body)
	if e != nil {
		return nil, e
	}
	return generated.DecideLoanRepayment200JSONResponse{Body: body, Headers: generated.DecideLoanRepayment200ResponseHeaders{ETag: etag(result.Version)}}, nil
}

func (h *Handler) ReviewApplicationSecurity(ctx context.Context, r generated.ReviewApplicationSecurityRequestObject) (generated.ReviewApplicationSecurityResponseObject, error) {
	if e := authorized(ctx); e != nil {
		return nil, e
	}
	if r.Body == nil {
		return nil, domainerror.BadRequest("BODY_REQUIRED", errors.New("требуется тело"))
	}
	v, e := version(r.Params.IfMatch)
	if e != nil {
		return nil, e
	}
	actor, _ := auth.AnalystID(ctx)
	reason := ""
	if r.Body.PublicReason != nil {
		reason = *r.Body.PublicReason
	}
	result, e := h.useCase.Review(ctx, servicing.SecurityReview{ApplicationID: r.ApplicationId, SecurityID: r.SecurityId, ActorID: actor, Key: r.Params.IdempotencyKey, Expected: v, Status: string(r.Body.Status), Reason: reason})
	if e != nil {
		return nil, mapError(e)
	}
	body, e := decode[common.SecurityItem](result.Body)
	if e != nil {
		return nil, e
	}
	return generated.ReviewApplicationSecurity200JSONResponse{Body: body, Headers: generated.ReviewApplicationSecurity200ResponseHeaders{ETag: etag(result.Version)}}, nil
}

func requestError(w http.ResponseWriter, r *http.Request, err error) {
	domainerror.Write(w, r, domainerror.BadRequest("INVALID_REQUEST", err))
}
