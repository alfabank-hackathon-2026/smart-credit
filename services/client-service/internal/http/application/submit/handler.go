package submit

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/generated"
	applicationget "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/get"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/domainerror"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/middleware"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

func (h *Handler) Handle(ctx context.Context, request generated.SubmitApplicationRequestObject) (generated.SubmitApplicationResponseObject, error) {
	client, ok := middleware.Client(ctx)
	if !ok {
		return problemResponse{domainerror.Problem(ctx, http.StatusUnauthorized, "UNAUTHORIZED", "Требуется действительная сессия.")}, nil
	}
	if !client.CanSubmit {
		return problemResponse{domainerror.Problem(ctx, http.StatusForbidden, "SUBMIT_NOT_ALLOWED", "У вашей учётной записи нет права отправлять заявки от имени компании.")}, nil
	}
	if request.ApplicationId == uuid.Nil || request.Params.IdempotencyKey == uuid.Nil {
		return problemResponse{domainerror.Problem(ctx, http.StatusBadRequest, "INVALID_SUBMIT_REQUEST", "ID заявки и Idempotency-Key должны быть ненулевыми UUID.")}, nil
	}
	application, err := h.usecase.Execute(ctx, model.SubmitApplicationParams{
		OrgID: client.OrgID, UserID: client.UserID, ApplicationID: request.ApplicationId,
		IdempotencyID: request.Params.IdempotencyKey,
	})
	if err != nil {
		return problemResponse{domainerror.Map(ctx, err)}, nil
	}
	h.logger.InfoContext(ctx, "submission request accepted", "operation", "application.submit", "application_id", request.ApplicationId.String())
	return generated.SubmitApplication200JSONResponse(applicationget.ToResponse(application)), nil
}

type problemResponse struct{ common.Problem }

func (r problemResponse) VisitSubmitApplicationResponse(w http.ResponseWriter) error {
	domainerror.Write(w, r.Problem)
	return nil
}
