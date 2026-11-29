package workflow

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

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	flow "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/workflow"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/documentdelivery"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	documenthandler "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/document"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/domainerror"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/etag"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/middleware"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

const (
	operationDocumentRequests = "document-requests"
	operationDocumentReview   = "document-review"
	operationPackages         = "packages"
	codeUnauthorized          = "UNAUTHORIZED"
	operationRecommendations  = "recommendations"
	kindUnauthorized          = "unauthorized"
	kindSyntax                = "syntax"
)

type Usecase interface {
	StageDocument(context.Context, model.WorkflowCommand, model.AddApplicationDocumentParams) (common.DocumentMetadata, error)
	ReadDocument(context.Context, model.WorkflowCommand, uuid.UUID) (model.DocumentContent, error)
	Execute(context.Context, model.WorkflowCommand) (model.WorkflowWorkspace, error)
}
type (
	ServiceVerifier interface{ Verify(string) error }
	Handler         struct {
		usecase  Usecase
		service  ServiceVerifier
		verifier middleware.Verifier
	}
)

type recommendationProblem struct {
	common.Problem
	RecommendationCheck *model.RecommendationCheck `json:"recommendation_check"`
}

func New(usecase Usecase, service ServiceVerifier, verifier middleware.Verifier) *Handler {
	return &Handler{usecase: usecase, service: service, verifier: verifier}
}

func (h *Handler) RegisterClient(router chi.Router) {
	base := "/client/assistances/{assistance_id}/workspace"
	router.Get(base, h.handle(false, "read"))
	router.Get(base+"/documents/{document_id}", h.download(false))
	router.Post(base+"/document-requests/{request_id}/items/{item_id}/documents", h.uploadRequested)
	router.Put(base+"/need", h.handle(false, "need"))
	for _, action := range []string{recommendationReviewAction, packageReviewAction, "complete"} {
		router.Post(base+"/"+action, h.handle(false, action))
	}
}

func (h *Handler) RegisterInternal(router chi.Router) {
	base := "/internal/client/assistances/{assistance_id}/workspace"
	router.Get(base, h.handle(true, "read"))
	router.Get(base+"/documents/{document_id}", h.download(true))
	router.Post(base+"/documents", h.upload)
	for _, action := range []string{operationRecommendations, operationPackages, operationDocumentRequests, operationDocumentReview, recommendationReviewAction, packageReviewAction} {
		router.Post(base+"/"+action, h.handle(true, action))
	}
}

func (h *Handler) command(w http.ResponseWriter, r *http.Request, agent bool) (model.WorkflowCommand, bool) {
	c := model.WorkflowCommand{Agent: agent}
	var err error
	c.AssistanceID, err = uuid.Parse(chi.URLParam(r, "assistance_id"))
	if err != nil || c.AssistanceID == uuid.Nil {
		writeError(w, r, domain.WorkflowInvalid("INVALID_ASSISTANCE_ID", "Проверьте идентификатор сопровождения."))
		return c, false
	}
	if !agent {
		c.Actor, _ = middleware.Client(r.Context())
		if c.Actor.UserID == uuid.Nil {
			writeError(w, r, &domain.WorkflowError{Kind: kindUnauthorized, Code: codeUnauthorized, Detail: "Нужна сессия клиента."})
			return c, false
		}
	} else {
		serviceToken := bearer(r.Header, "Authorization")
		token := bearer(r.Header, "X-Agent-Authorization")
		if h.service == nil || h.verifier == nil || serviceToken == "" || token == "" {
			writeError(w, r, &domain.WorkflowError{Kind: kindUnauthorized, Code: codeUnauthorized, Detail: "Нужны токены сервиса и агента."})
			return c, false
		}
		if err := h.service.Verify(serviceToken); err != nil {
			writeError(w, r, &domain.WorkflowError{Kind: kindUnauthorized, Code: codeUnauthorized, Detail: "Не подтверждена идентичность сервиса."})
			return c, false
		}
		c.Actor, err = h.verifier.Verify(r.Context(), token)
		if err != nil || c.Actor.Role != "AGENT" {
			writeError(w, r, domain.ErrAssistanceNotFound)
			return c, false
		}
		c.PartnerID, _ = uuid.Parse(r.Header.Get("X-Partner-ID"))
		c.AssignmentID, _ = uuid.Parse(r.Header.Get("X-Assignment-ID"))
		c.GrantID, _ = uuid.Parse(r.Header.Get("X-Grant-ID"))
	}
	if r.Method != http.MethodGet {
		c.Key, _ = uuid.Parse(r.Header.Get("Idempotency-Key"))
		c.Version, _ = etag.ParseIfMatch(r.Header.Get("If-Match"))
	}
	return c, true
}

func (h *Handler) handle(agent bool, action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, ok := h.command(w, r, agent)
		if !ok {
			return
		}
		c.Action = action
		var target any
		var packageBody struct {
			flow.PackageInput
			DocumentBindings []model.DocumentBinding `json:"document_bindings,omitempty"`
		}
		switch action {
		case operationDocumentRequests:
			c.DocumentRequest = &model.DocumentRequestInput{}
			target = c.DocumentRequest
		case operationDocumentReview:
			c.DocumentReview = &model.DocumentReview{}
			target = c.DocumentReview
		case "need":
			c.Need = &api.CreateNeed{}
			target = c.Need
		case operationRecommendations:
			c.Recommendation = &flow.RecommendationInput{}
			target = c.Recommendation
		case recommendationReviewAction:
			c.RecommendationReview = &flow.RecommendationReview{}
			target = c.RecommendationReview
		case operationPackages:
			c.Package = &packageBody.PackageInput
			target = &packageBody
		case packageReviewAction:
			c.PackageReview = &flow.PackageReview{}
			target = c.PackageReview
		}
		if target != nil && !decode(w, r, target) {
			return
		}
		c.DocumentBindings = packageBody.DocumentBindings
		result, err := h.usecase.Execute(r.Context(), c)
		if err != nil {
			writeError(w, r, err)
			return
		}
		var version int64
		switch action {
		case operationDocumentRequests:
			version = result.DocumentRequests[len(result.DocumentRequests)-1].Version
		case operationDocumentReview:
			for _, request := range result.DocumentRequests {
				if request.ID == c.DocumentReview.RequestID {
					version = request.Version
				}
			}
		case operationRecommendations:
			version = result.Recommendation.Version
		case operationPackages:
			version = result.ChangeSet.Version
		case "need":
			version = result.Need.NeedVersion
		default:
			version = result.Assistance.RequestVersion
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("ETag", strconv.Quote(strconv.FormatInt(version, 10)))
		switch action {
		case operationRecommendations:
			httpjson.Write(w, 200, result.Recommendation)
		case operationPackages:
			httpjson.Write(w, 200, result.ChangeSet)
		default:
			httpjson.Write(w, 200, result)
		}
	}
}

func bearer(headers http.Header, name string) string {
	values := headers.Values(name)
	if len(values) != 1 {
		return ""
	}
	fields := strings.Fields(values[0])
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
		return ""
	}
	return fields[1]
}

func decode(w http.ResponseWriter, r *http.Request, target any) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256*1024))
	var object map[string]json.RawMessage
	if err != nil || json.Unmarshal(raw, &object) != nil || object == nil {
		writeError(w, r, &domain.WorkflowError{Kind: kindSyntax, Code: "INVALID_WORKFLOW_BODY", Detail: "Ожидается JSON-объект допустимого размера."})
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil {
		writeError(w, r, &domain.WorkflowError{Kind: kindSyntax, Code: "INVALID_WORKFLOW_BODY", Detail: "Проверьте поля запроса."})
		return false
	}
	for _, value := range object {
		if containsNull(value) {
			writeError(w, r, domain.WorkflowInvalid("INVALID_NULL", "Пропустите неизвестные поля вместо null."))
			return false
		}
	}
	return true
}

func containsNull(raw json.RawMessage) bool {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return false
	}
	return nullValue(value)
}

func nullValue(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case map[string]any:
		for _, child := range v {
			if nullValue(child) {
				return true
			}
		}
	case []any:
		for _, child := range v {
			if nullValue(child) {
				return true
			}
		}
	}
	return false
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	status := 0
	code := ""
	detail := ""
	var failure *domain.WorkflowError
	switch {
	case errors.As(err, &failure):
		code = failure.Code
		detail = failure.Detail
		switch failure.Kind {
		case kindSyntax:
			status = 400
		case "conflict":
			status = 409
		case "forbidden":
			status = 403
		case kindUnauthorized:
			status = 401
		default:
			status = 422
		}
	case errors.Is(err, domain.ErrAssistanceNotFound):
		status = 404
		code = "ASSISTANCE_NOT_FOUND"
		detail = "Сопровождение недоступно."
	case errors.Is(err, domain.ErrAssistanceClosed):
		status = 409
		code = "REQUEST_CLOSED"
		detail = "Сопровождение завершено."
	case errors.Is(err, domain.ErrAssistanceVersion), errors.Is(err, domain.ErrScopeChanged):
		status = 409
		code = "VERSION_CONFLICT"
		detail = "Данные изменились. Обновите страницу."
	case errors.Is(err, domain.ErrInvalidNeed):
		status = 422
		code = "INVALID_NEED"
		detail = "Проверьте данные потребности."
	}
	if status == 0 {
		domainerror.Write(w, domainerror.Map(r.Context(), err))
		return
	}
	problem := domainerror.Problem(r.Context(), status, code, detail)
	if failure != nil && failure.RecommendationCheck != nil {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(recommendationProblem{problem, failure.RecommendationCheck})
		return
	}
	domainerror.Write(w, problem)
}

func (h *Handler) upload(w http.ResponseWriter, r *http.Request) {
	c, ok := h.command(w, r, true)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 5*1024*1024+64*1024)
	reader, err := r.MultipartReader()
	if err != nil {
		writeError(w, r, domain.ErrInvalidDocumentUpload)
		return
	}
	params, err := documenthandler.ParseUpload(reader)
	if err != nil {
		writeError(w, r, domain.ErrInvalidDocumentUpload)
		return
	}
	value, err := h.usecase.StageDocument(r.Context(), c, params)
	if err != nil {
		writeError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpjson.Write(w, 200, value)
}

func (h *Handler) download(agent bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, ok := h.command(w, r, agent)
		if !ok {
			return
		}
		id, err := uuid.Parse(chi.URLParam(r, "document_id"))
		if err != nil {
			writeError(w, r, domain.ErrDocumentNotFound)
			return
		}
		value, err := h.usecase.ReadDocument(r.Context(), c, id)
		if err != nil {
			writeError(w, r, err)
			return
		}
		documentdelivery.Headers(w, value.FileName, value.Content, "application/octet-stream", r.URL.Query().Get("download") == "true")
		_, _ = w.Write(value.Content)
	}
}

func (h *Handler) uploadRequested(w http.ResponseWriter, r *http.Request) {
	c, ok := h.command(w, r, false)
	if !ok {
		return
	}
	var err error
	c.DocumentRequestID, err = uuid.Parse(chi.URLParam(r, "request_id"))
	if err != nil || c.DocumentRequestID == uuid.Nil {
		writeError(w, r, domain.ErrDocumentNotFound)
		return
	}
	c.DocumentItemID, err = uuid.Parse(chi.URLParam(r, "item_id"))
	if err != nil || c.DocumentItemID == uuid.Nil {
		writeError(w, r, domain.ErrDocumentNotFound)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, documentdelivery.MaxSize+64*1024)
	reader, err := r.MultipartReader()
	if err != nil {
		writeError(w, r, domain.ErrInvalidDocumentUpload)
		return
	}
	params, err := documenthandler.ParseUpload(reader)
	if err != nil {
		writeError(w, r, domain.ErrInvalidDocumentUpload)
		return
	}
	value, err := h.usecase.StageDocument(r.Context(), c, params)
	if err != nil {
		writeError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpjson.Write(w, 200, value)
}
