package domainerror

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/requirements"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
)

type traceKey struct{}

func Trace(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := uuid.NewString()
		w.Header().Set("X-Trace-ID", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), traceKey{}, id)))
	})
}

func Problem(ctx context.Context, status int, code, detail string) common.Problem {
	id := TraceID(ctx)
	if id == "" {
		id = uuid.NewString()
	}
	return common.Problem{
		Type: "about:blank", Title: http.StatusText(status), Status: status,
		Code: code, Detail: &detail, TraceId: id,
	}
}

func TraceID(ctx context.Context) string {
	id, _ := ctx.Value(traceKey{}).(string)
	return id
}

func Map(ctx context.Context, err error) common.Problem {
	if errors.Is(err, storage.ErrUnavailable) {
		return Problem(ctx, 503, "DOCUMENT_STORAGE_UNAVAILABLE", "Хранилище документов временно недоступно. Повторите запрос.")
	}
	var rule *requirements.RuleError
	if errors.As(err, &rule) {
		switch rule.Code {
		case requirements.InvalidProfile, requirements.LegalFormINNMismatch, requirements.InvalidTaxPeriod, requirements.UnsupportedTaxCombination, requirements.RequirementsNotMet, requirements.InvalidDocumentCoverage, requirements.UnknownRequirement:
			return Problem(ctx, http.StatusUnprocessableEntity, rule.Code, rule.Error())
		default:
			return internal(ctx, err)
		}
	}
	if errors.Is(err, domain.ErrProfileIdentityImmutable) {
		return Problem(ctx, 409, "PROFILE_IDENTITY_IMMUTABLE", "ИНН профиля нельзя изменить.")
	}
	if errors.Is(err, domain.ErrStaleInfoRequest) {
		return Problem(ctx, 409, "STALE_INFO_REQUEST", "Запрос банка изменился; обновите заявку.")
	}
	var validation *domain.ValidationError
	if errors.As(err, &validation) {
		code := "INVALID_APPLICATION"
		if errors.Is(err, domain.ErrInvalidInfoResponse) {
			code = "INVALID_INFO_RESPONSE"
		}
		if errors.Is(err, domain.ErrInvalidDocumentUpload) {
			code = "INVALID_DOCUMENT"
		}
		return Problem(ctx, http.StatusUnprocessableEntity, code, strings.Join(validation.Issues, " "))
	}
	return mapDomainError(ctx, err)
}

func mapDomainError(ctx context.Context, err error) common.Problem {
	switch {
	case errors.Is(err, domain.ErrCompanyNotFound):
		return Problem(ctx, http.StatusNotFound, "COMPANY_NOT_FOUND", "Профиль компании не найден.")
	case errors.Is(err, domain.ErrProductNotFound):
		return Problem(ctx, http.StatusNotFound, "PRODUCT_NOT_FOUND", "Продукт не найден.")
	case errors.Is(err, domain.ErrApplicationNotFound):
		return Problem(ctx, http.StatusNotFound, "APPLICATION_NOT_FOUND", "Заявка не найдена.")
	case errors.Is(err, domain.ErrDocumentNotFound):
		return Problem(ctx, http.StatusNotFound, "DOCUMENT_NOT_FOUND", "Документ не найден.")
	case errors.Is(err, domain.ErrStorageUnavailable):
		return Problem(ctx, http.StatusServiceUnavailable, "STORAGE_UNAVAILABLE", "Хранилище документов временно недоступно. Повторите попытку позже.")
	case errors.Is(err, domain.ErrApplicationVersionConflict):
		return Problem(ctx, http.StatusConflict, "APPLICATION_VERSION_CONFLICT", "Заявка уже изменена; обновите карточку и повторите запрос.")
	case errors.Is(err, domain.ErrPartnerDraftHandedOff):
		return Problem(ctx, http.StatusConflict, "PARTNER_DRAFT_HANDED_OFF", "Папка уже передана в банк.")
	case errors.Is(err, domain.ErrApplicationNotDraft):
		return Problem(ctx, http.StatusConflict, "APPLICATION_STATE_CONFLICT", "Редактировать и удалять можно только черновик заявки.")
	case errors.Is(err, domain.ErrApplicationDocumentState):
		return Problem(ctx, http.StatusConflict, "APPLICATION_STATE_CONFLICT", "Документ нельзя добавить в текущем состоянии заявки.")
	case errors.Is(err, domain.ErrCompanyAlreadyExists):
		return Problem(ctx, http.StatusConflict, "COMPANY_ALREADY_EXISTS", "Профиль компании уже существует; укажите актуальный If-Match.")
	case errors.Is(err, domain.ErrCompanyVersionConflict):
		return Problem(ctx, http.StatusConflict, "COMPANY_VERSION_CONFLICT", "Профиль компании уже изменён; обновите данные и повторите запрос.")
	case errors.Is(err, domain.ErrIdempotencyConflict):
		return Problem(ctx, http.StatusConflict, "IDEMPOTENCY_CONFLICT", "Этот Idempotency-Key уже использован с другим запросом.")
	case errors.Is(err, domain.ErrInvalidCompanyProfile):
		return Problem(ctx, http.StatusUnprocessableEntity, "INVALID_COMPANY_PROFILE", "Профиль компании заполнен некорректно.")
	case errors.Is(err, domain.ErrInvalidApplication):
		return Problem(ctx, http.StatusUnprocessableEntity, "INVALID_APPLICATION", "Проверьте обязательные поля заявки и документы выбранного продукта.")
	case errors.Is(err, domain.ErrInvalidApplicationPatch):
		return Problem(ctx, http.StatusUnprocessableEntity, "INVALID_APPLICATION_FORM", "Форма заявки заполнена некорректно.")
	case errors.Is(err, domain.ErrApplicationDocumentType):
		return Problem(ctx, http.StatusUnprocessableEntity, "INVALID_DOCUMENT_TYPE", "Тип документа не разрешён для этой заявки.")
	case errors.Is(err, domain.ErrApplicationInfoConflict):
		return Problem(ctx, http.StatusConflict, "APPLICATION_STATE_CONFLICT", "Запрос банка уже обработан или заявка находится в другом состоянии.")
	case errors.Is(err, domain.ErrInvalidInfoResponse):
		return Problem(ctx, http.StatusUnprocessableEntity, "INVALID_INFO_RESPONSE", "Ответ на запрос банка заполнен некорректно.")
	case errors.Is(err, domain.ErrApplicationOfferConflict):
		return Problem(ctx, http.StatusConflict, "OFFER_ACTION_CONFLICT", "Оферта уже обработана, истекла или заявка находится в другом состоянии.")
	case errors.Is(err, domain.ErrInvalidOfferAction):
		return Problem(ctx, http.StatusUnprocessableEntity, "INVALID_OFFER_ACTION", "Оферта для действия указана некорректно.")
	case errors.Is(err, domain.ErrScheduleReofferRequired):
		return Problem(ctx, http.StatusConflict, "SCHEDULE_REOFFER_REQUIRED", "Даты графика устарели. Банк пересчитает условия и направит новое предложение для вашего согласия.")
	case errors.Is(err, domain.ErrApplicationSignConflict):
		return Problem(ctx, http.StatusConflict, "SIGN_ACTION_CONFLICT", "Заявка не готова к подписанию или оферта уже обработана.")
	case errors.Is(err, domain.ErrInvalidSignAction):
		return Problem(ctx, http.StatusUnprocessableEntity, "INVALID_SIGN_ACTION", "Данные для подписания указаны некорректно.")
	case errors.Is(err, domain.ErrApplicationCancelConflict):
		return Problem(ctx, http.StatusConflict, "CANCEL_ACTION_CONFLICT", "Заявку нельзя отозвать в текущем состоянии или другое действие ещё обрабатывается.")
	case errors.Is(err, domain.ErrInvalidCancelAction):
		return Problem(ctx, http.StatusUnprocessableEntity, "INVALID_CANCEL_ACTION", "Причина отзыва должна содержать не более 500 символов.")
	case errors.Is(err, domain.ErrInvalidDocumentUpload):
		return Problem(ctx, http.StatusUnprocessableEntity, "INVALID_DOCUMENT", "Файл документа заполнен некорректно.")
	}
	return internal(ctx, err)
}

func internal(ctx context.Context, err error) common.Problem {
	p := Problem(ctx, http.StatusInternalServerError, "INTERNAL_ERROR", "Не удалось обработать запрос.")
	telemetry.RecordHTTPError(ctx, err)
	return p
}

func Write(w http.ResponseWriter, p common.Problem) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(p)
}
