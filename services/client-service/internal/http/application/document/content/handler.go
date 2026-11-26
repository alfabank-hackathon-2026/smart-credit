package content

import (
	"context"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/generated"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/domainerror"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/middleware"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

func (h *Handler) Handle(ctx context.Context, request generated.GetInternalApplicationDocumentContentRequestObject) (generated.GetInternalApplicationDocumentContentResponseObject, error) {
	if _, ok := middleware.Staff(ctx); !ok {
		return problemResponse{domainerror.Problem(ctx, http.StatusUnauthorized, "UNAUTHORIZED", "Требуется действительная сессия сотрудника банка.")}, nil
	}
	if request.ApplicationId == uuid.Nil || request.DocumentId == uuid.Nil {
		return problemResponse{domainerror.Problem(ctx, http.StatusBadRequest, "INVALID_DOCUMENT_REQUEST", "ID заявки и документа должны быть ненулевыми UUID.")}, nil
	}
	document, err := h.usecase.Execute(ctx, model.GetDocumentContentParams{
		ApplicationID: request.ApplicationId, DocumentID: request.DocumentId,
	})
	if err != nil {
		return problemResponse{domainerror.Map(ctx, err)}, nil
	}
	return documentResponse{document}, nil
}

type documentResponse struct{ model.DocumentContent }

func (r documentResponse) VisitGetInternalApplicationDocumentContentResponse(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", contentType(r.FileName, r.Content))
	w.Header().Set("Content-Length", strconv.Itoa(len(r.Content)))
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": r.FileName}))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(r.Content)
	return err
}

type problemResponse struct{ common.Problem }

func (r problemResponse) VisitGetInternalApplicationDocumentContentResponse(w http.ResponseWriter) error {
	domainerror.Write(w, r.Problem)
	return nil
}

func contentType(name string, content []byte) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".txt":
		return "text/plain; charset=utf-8"
	case ".csv":
		return "text/csv; charset=utf-8"
	case ".pdf":
		return "application/pdf"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".doc":
		return "application/msword"
	case ".docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case ".xls":
		return "application/vnd.ms-excel"
	case ".xlsx":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	default:
		return http.DetectContentType(content)
	}
}

func (h *Handler) HandleClient(ctx context.Context, request generated.GetApplicationDocumentContentRequestObject) generated.GetApplicationDocumentContentResponseObject {
	actor, ok := middleware.Client(ctx)
	if !ok {
		return problemResponse{domainerror.Problem(ctx, 401, "UNAUTHORIZED", "Нужна сессия клиента.")}
	}
	if request.ApplicationId == uuid.Nil || request.DocumentId == uuid.Nil {
		return problemResponse{domainerror.Problem(ctx, 400, "INVALID_DOCUMENT_REQUEST", "Проверьте ID заявки и документа.")}
	}
	document, err := h.usecase.Execute(ctx, model.GetDocumentContentParams{ApplicationID: request.ApplicationId, DocumentID: request.DocumentId, OrgID: actor.OrgID})
	if err != nil {
		return problemResponse{domainerror.Map(ctx, err)}
	}
	return documentResponse{document}
}

func (r documentResponse) VisitGetApplicationDocumentContentResponse(w http.ResponseWriter) error {
	return r.VisitGetInternalApplicationDocumentContentResponse(w)
}

func (r problemResponse) VisitGetApplicationDocumentContentResponse(w http.ResponseWriter) error {
	domainerror.Write(w, r.Problem)
	return nil
}
