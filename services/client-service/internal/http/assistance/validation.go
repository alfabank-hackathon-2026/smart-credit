package assistance

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/domainerror"
)

func decode(w http.ResponseWriter, r *http.Request, target any) bool {
	const maximumBodySize = 64 * 1024
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maximumBodySize))
	var object map[string]json.RawMessage
	if err != nil || json.Unmarshal(raw, &object) != nil || object == nil {
		problem(w, r, http.StatusBadRequest, "BAD_REQUEST", "Ожидается один JSON-объект допустимого размера.")
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(target); err != nil {
		problem(w, r, http.StatusBadRequest, "BAD_REQUEST", "Некорректные или неизвестные поля запроса.")
		return false
	}
	var scope map[string]json.RawMessage
	if rawScope := object["scope"]; rawScope != nil && json.Unmarshal(rawScope, &scope) == nil && bytes.Equal(scope["application_id"], []byte("null")) {
		problem(w, r, http.StatusUnprocessableEntity, "INVALID_NULL", "Пропустите application_id, если заявки нет.")
		return false
	}
	for _, value := range object {
		if bytes.Equal(value, []byte("null")) {
			problem(w, r, http.StatusUnprocessableEntity, "INVALID_NULL", "Пропустите неизвестное поле вместо null.")
			return false
		}
	}
	return true
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, domain.ErrInvalidAssistancePage):
		problem(w, r, http.StatusBadRequest, "INVALID_PAGE", "Проверьте параметры списка сопровождений.")
	case errors.Is(err, domain.ErrInvalidNeed):
		problem(w, r, http.StatusUnprocessableEntity, "INVALID_NEED", err.Error())
	case errors.Is(err, domain.ErrInvalidAssistanceRequest):
		problem(w, r, http.StatusUnprocessableEntity, "INVALID_ASSISTANCE_REQUEST", err.Error())
	case errors.Is(err, domain.ErrAssistanceNotFound):
		problem(w, r, http.StatusNotFound, "NOT_FOUND", "Объект не найден.")
	case errors.Is(err, domain.ErrAssistanceVersion):
		problem(w, r, http.StatusConflict, err.Error(), "Объект изменился. Обновите данные и повторите запрос.")
	case errors.Is(err, domain.ErrAssistanceOpen):
		problem(w, r, http.StatusConflict, err.Error(), "Для этого объекта уже открыто сопровождение.")
	case errors.Is(err, domain.ErrAssistanceClosed):
		problem(w, r, http.StatusConflict, err.Error(), "Сопровождение уже закрыто.")
	case errors.Is(err, domain.ErrAssistanceDraft):
		problem(w, r, http.StatusConflict, err.Error(), "Запрос помощи доступен для черновика.")
	case errors.Is(err, domain.ErrAssistanceDraftDeleted):
		problem(w, r, http.StatusGone, err.Error(), "Связанный черновик удалён.")
	case pgconn.SafeToRetry(err):
		problem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Повторите запрос с тем же ключом.")
	default:
		w.Header().Set("Cache-Control", "no-store")
		domainerror.Write(w, domainerror.Map(r.Context(), err))
	}
}
